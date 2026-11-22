package smb

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/qtopie/blackhole/internal/config"
)

func startTestSMBServer(t *testing.T) (*Server, string) {
	tmpDir, err := os.MkdirTemp("", "smb_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	cfg := &config.Config{
		SMBPort:  "0", // random free port
		ShareDir: tmpDir,
	}

	srv := NewServer(cfg)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind test listener: %v", err)
	}
	srv.listener = l

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go srv.handleConnection(conn)
		}
	}()

	addr := l.Addr().String()
	return srv, addr
}

func sendNetBIOSPacket(conn net.Conn, payload []byte) ([]byte, error) {
	hdr := []byte{
		0x00,
		byte(len(payload) >> 16),
		byte(len(payload) >> 8),
		byte(len(payload)),
	}
	if _, err := conn.Write(hdr); err != nil {
		return nil, err
	}
	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}

	respHdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, respHdr); err != nil {
		return nil, err
	}
	respLen := int(respHdr[1])<<16 | int(respHdr[2])<<8 | int(respHdr[3])
	respBuf := make([]byte, respLen)
	if _, err := io.ReadFull(conn, respBuf); err != nil {
		return nil, err
	}
	return respBuf, nil
}

func TestSMB1NegotiateUpgrade(t *testing.T) {
	srv, addr := startTestSMBServer(t)
	defer srv.listener.Close()
	defer os.RemoveAll(srv.cfg.ShareDir)

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("failed to dial test smb server: %v", err)
	}
	defer conn.Close()

	// Build SMB1 Negotiate Packet with SMB 2.??? dialect
	dialects := []string{"PC NETWORK PROGRAM 1.0", "NT LM 0.12", "SMB 2.???"}
	var byteArea bytes.Buffer
	for _, d := range dialects {
		byteArea.WriteByte(0x02)
		byteArea.WriteString(d)
		byteArea.WriteByte(0x00)
	}

	smb1Hdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComNegotiate,
		Flags:   0x18,
		Flags2:  0xC853,
		MID:     1,
	}

	reqBuf := new(bytes.Buffer)
	_ = binary.Write(reqBuf, binary.LittleEndian, smb1Hdr)
	reqBuf.WriteByte(0) // WordCount = 0
	var bCount [2]byte
	binary.LittleEndian.PutUint16(bCount[:], uint16(byteArea.Len()))
	reqBuf.Write(bCount[:])
	reqBuf.Write(byteArea.Bytes())

	resp, err := sendNetBIOSPacket(conn, reqBuf.Bytes())
	if err != nil {
		t.Fatalf("failed to send/receive packet: %v", err)
	}

	if len(resp) < 32 {
		t.Fatalf("response too short: %d", len(resp))
	}

	if resp[0] != 0xFF || resp[1] != 'S' || resp[2] != 'M' || resp[3] != 'B' {
		t.Fatalf("expected SMB1 magic in upgrade response, got %q", resp[:4])
	}

	wordCount := resp[32]
	if wordCount != 1 {
		t.Fatalf("expected WordCount = 1, got %d", wordCount)
	}

	selectedDialect := binary.LittleEndian.Uint16(resp[33:35])
	if selectedDialect != 2 { // "SMB 2.???" is at index 2
		t.Errorf("expected selected dialect index 2, got %d", selectedDialect)
	}
}

func TestSMB1NegotiateNTLM(t *testing.T) {
	srv, addr := startTestSMBServer(t)
	defer srv.listener.Close()
	defer os.RemoveAll(srv.cfg.ShareDir)

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("failed to dial test smb server: %v", err)
	}
	defer conn.Close()

	// Build SMB1 Negotiate Packet with ONLY NT LM 0.12 dialect
	dialects := []string{"PC NETWORK PROGRAM 1.0", "NT LM 0.12"}
	var byteArea bytes.Buffer
	for _, d := range dialects {
		byteArea.WriteByte(0x02)
		byteArea.WriteString(d)
		byteArea.WriteByte(0x00)
	}

	smb1Hdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComNegotiate,
		Flags:   0x18,
		Flags2:  0xC801,
		MID:     1,
	}

	reqBuf := new(bytes.Buffer)
	_ = binary.Write(reqBuf, binary.LittleEndian, smb1Hdr)
	reqBuf.WriteByte(0)
	var bCount [2]byte
	binary.LittleEndian.PutUint16(bCount[:], uint16(byteArea.Len()))
	reqBuf.Write(bCount[:])
	reqBuf.Write(byteArea.Bytes())

	resp, err := sendNetBIOSPacket(conn, reqBuf.Bytes())
	if err != nil {
		t.Fatalf("failed to send/receive packet: %v", err)
	}

	if len(resp) < 32 {
		t.Fatalf("response too short: %d", len(resp))
	}

	wordCount := resp[32]
	if wordCount != 17 {
		t.Fatalf("expected WordCount = 17 for NT LM 0.12, got %d", wordCount)
	}

	dialectIdx := binary.LittleEndian.Uint16(resp[33:35])
	if dialectIdx != 1 { // "NT LM 0.12" is at index 1
		t.Errorf("expected dialect index 1, got %d", dialectIdx)
	}

	// Verify Capabilities contain UNICODE (0x0001) and LARGE_FILES (0x0010)
	caps := binary.LittleEndian.Uint32(resp[51:55])
	if (caps & 0x0001) == 0 {
		t.Errorf("expected CAP_UNICODE set, got 0x%08X", caps)
	}
}

func TestSMB1FileWriteWorkflow(t *testing.T) {
	srv, addr := startTestSMBServer(t)
	defer srv.listener.Close()
	defer os.RemoveAll(srv.cfg.ShareDir)

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	// 1. SessionSetup
	setupHdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComSessionSetupAndX,
		MID:     1,
	}
	buf := new(bytes.Buffer)
	_ = binary.Write(buf, binary.LittleEndian, setupHdr)
	buf.WriteByte(0)
	buf.Write([]byte{0, 0})
	resp, err := sendNetBIOSPacket(conn, buf.Bytes())
	if err != nil || len(resp) < 32 {
		t.Fatalf("SessionSetup failed: %v", err)
	}

	// 2. TreeConnect
	treeHdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComTreeConnectAndX,
		UID:     1,
		MID:     2,
	}
	buf.Reset()
	_ = binary.Write(buf, binary.LittleEndian, treeHdr)
	buf.WriteByte(0)
	buf.Write([]byte{0, 0})
	resp, err = sendNetBIOSPacket(conn, buf.Bytes())
	if err != nil || len(resp) < 32 {
		t.Fatalf("TreeConnect failed: %v", err)
	}

	// 3. NTCreate file: xiaomi_camera_videos/record.mp4
	createHdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComNTCreateAndX,
		TID:     1,
		UID:     1,
		MID:     3,
	}
	targetRelPath := "xiaomi_camera_videos/test_record.mp4"
	createWords := make([]uint16, 24)
	createWords[2] = uint16(len(targetRelPath)) // NameLength (Word 2, offset 4)
	createWords[16] = 5                         // CreateDisposition = FILE_OVERWRITE_IF

	buf.Reset()
	_ = binary.Write(buf, binary.LittleEndian, createHdr)
	buf.WriteByte(24) // WordCount = 24
	for _, w := range createWords {
		var wb [2]byte
		binary.LittleEndian.PutUint16(wb[:], w)
		buf.Write(wb[:])
	}
	var bLen [2]byte
	binary.LittleEndian.PutUint16(bLen[:], uint16(len(targetRelPath)+1))
	buf.Write(bLen[:])
	buf.WriteString(targetRelPath)
	buf.WriteByte(0)

	resp, err = sendNetBIOSPacket(conn, buf.Bytes())
	if err != nil || len(resp) < 32+1+34*2 {
		t.Fatalf("NTCreate failed: %v", err)
	}
	fid := binary.LittleEndian.Uint16(resp[33+3*2 : 33+4*2])

	// 4. WriteAndX chunk data
	testData := []byte("MIJIA_CAMERA_VIDEO_CHUNK_DATA_TEST_12345678")
	writeHdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComWriteAndX,
		TID:     1,
		UID:     1,
		MID:     4,
	}
	writeWords := make([]uint16, 14)
	writeWords[2] = fid                            // FID
	writeWords[3] = 0                              // OffsetLow
	writeWords[10] = uint16(len(testData))         // DataLength
	writeWords[11] = 32 + 1 + 14*2 + 2             // DataOffset from header start (32+1+28+2=63) -> relative to body: 31

	buf.Reset()
	_ = binary.Write(buf, binary.LittleEndian, writeHdr)
	buf.WriteByte(14)
	for _, w := range writeWords {
		var wb [2]byte
		binary.LittleEndian.PutUint16(wb[:], w)
		buf.Write(wb[:])
	}
	var wbLen [2]byte
	binary.LittleEndian.PutUint16(wbLen[:], uint16(len(testData)))
	buf.Write(wbLen[:])
	buf.Write(testData)

	resp, err = sendNetBIOSPacket(conn, buf.Bytes())
	if err != nil || len(resp) < 32 {
		t.Fatalf("WriteAndX failed: %v", err)
	}

	// 5. Close FID
	closeHdr := SMB1Header{
		Magic:   [4]byte{0xFF, 'S', 'M', 'B'},
		Command: SMBComClose,
		TID:     1,
		UID:     1,
		MID:     5,
	}
	buf.Reset()
	_ = binary.Write(buf, binary.LittleEndian, closeHdr)
	buf.WriteByte(3)
	var fidBytes [2]byte
	binary.LittleEndian.PutUint16(fidBytes[:], fid)
	buf.Write(fidBytes[:])
	buf.Write([]byte{0, 0, 0, 0}) // Time
	buf.Write([]byte{0, 0})       // ByteCount = 0

	resp, err = sendNetBIOSPacket(conn, buf.Bytes())
	if err != nil || len(resp) < 32 {
		t.Fatalf("Close failed: %v", err)
	}

	// Verify file was written to disk!
	expectedFile := filepath.Join(srv.cfg.ShareDir, targetRelPath)
	content, err := os.ReadFile(expectedFile)
	if err != nil {
		t.Fatalf("failed to read expected file from disk: %v", err)
	}
	if !bytes.Equal(content, testData) {
		t.Errorf("expected file content %q, got %q", testData, content)
	}
}

func TestSMB1NetBIOSSessionRequest(t *testing.T) {
	srv, addr := startTestSMBServer(t)
	defer srv.Shutdown(nil)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	// NetBIOS Session Request (0x81, length 68, called + calling name)
	req := make([]byte, 4+68)
	req[0] = 0x81
	req[1] = 0x00
	req[2] = 0x00
	req[3] = 68

	_, err = conn.Write(req)
	if err != nil {
		t.Fatalf("write session request: %v", err)
	}

	// Server should respond with Positive Session Response: 0x82 0x00 0x00 0x00
	resp := make([]byte, 4)
	if _, err := io.ReadFull(conn, resp); err != nil {
		t.Fatalf("read session response: %v", err)
	}

	if resp[0] != 0x82 {
		t.Errorf("expected 0x82 (Positive Session Response), got 0x%02X", resp[0])
	}
}
