package smb

import (
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SMB1 Command Codes
const (
	SMBComCreateDirectory   byte = 0x00
	SMBComDeleteDirectory   byte = 0x01
	SMBComClose             byte = 0x04
	SMBComFlush             byte = 0x05
	SMBComDelete            byte = 0x06
	SMBComCheckDirectory    byte = 0x10
	SMBComWriteAndX         byte = 0x2F
	SMBComTransaction2      byte = 0x32
	SMBComNegotiate         byte = 0x72
	SMBComSessionSetupAndX  byte = 0x73
	SMBComTreeConnectAndX   byte = 0x75
	SMBComNTCreateAndX      byte = 0xA2
)

// SMB1 Header (32 bytes)
type SMB1Header struct {
	Magic     [4]byte // 0xFF, 'S', 'M', 'B'
	Command   byte
	Status    uint32
	Flags     byte
	Flags2    uint16
	PIDHigh   uint16
	Signature [8]byte
	Reserved  uint16
	TID       uint16
	PIDLow    uint16
	UID       uint16
	MID       uint16
}

type smb1FileHandle struct {
	file *os.File
	path string
	isDir bool
}

type smb1ConnState struct {
	mu          sync.Mutex
	nextFID     uint16
	openFiles   map[uint16]*smb1FileHandle
	connectedTID uint16
	sessionUID  uint16
}

func newSMB1ConnState() *smb1ConnState {
	return &smb1ConnState{
		nextFID:     10,
		openFiles:   make(map[uint16]*smb1FileHandle),
		connectedTID: 1,
		sessionUID:  1,
	}
}

func (s *Server) handleSMB1Packet(conn net.Conn, s1State *smb1ConnState, packet []byte) {
	if len(packet) < 32 {
		return
	}

	var reqHdr SMB1Header
	buf := bytes.NewReader(packet[:32])
	if err := binary.Read(buf, binary.LittleEndian, &reqHdr); err != nil {
		return
	}

	reqBody := packet[32:]
	respHdr, words, bytesArea := s.processSMB1Command(s1State, reqHdr, reqBody)
	if respHdr != nil {
		s.sendSMB1Packet(conn, *respHdr, words, bytesArea)
	}
}

func (s *Server) processSMB1Command(s1State *smb1ConnState, reqHdr SMB1Header, reqBody []byte) (*SMB1Header, []uint16, []byte) {
	respHdr := reqHdr
	respHdr.Status = 0 // STATUS_SUCCESS
	respHdr.Flags = 0x88 // SERVER_TO_REDIR | CASE_INSENSITIVE
	respHdr.Flags2 = 0xC801 // UNICODE | ERR_STATUS | LONG_NAMES

	switch reqHdr.Command {
	case SMBComNegotiate:
		// Extract dialect strings from reqBody
		dialects := parseSMB1Dialects(reqBody)
		
		// Check for SMB2 dialect upgrade ("SMB 2.002" or "SMB 2.???")
		for idx, d := range dialects {
			if d == "SMB 2.???" || d == "SMB 2.002" {
				// SMB1 NegProt Response selecting SMB2 dialect
				respHdr.Flags2 = 0xC853 // Enable Extended Security
				words := []uint16{uint16(idx)}
				return &respHdr, words, nil
			}
		}

		// Fallback to NT LM 0.12 (standard SMB 1.0)
		ntlmIdx := -1
		for idx, d := range dialects {
			if d == "NT LM 0.12" {
				ntlmIdx = idx
				break
			}
		}

		if ntlmIdx == -1 {
			// Select the first dialect if NT LM 0.12 wasn't explicitly named
			ntlmIdx = 0
		}

		nowFileTime := uint64(time.Now().UnixNano()/100) + 116444736000000000
		words := make([]uint16, 17)
		words[0] = uint16(ntlmIdx)                      // Dialect index
		words[1] = 0x03                                 // SecurityMode: USER_LEVEL | ENCRYPT_PASSWORDS
		words[2] = 50                                   // MaxMpxCount
		words[3] = 1                                    // MaxNumberVcs
		words[4] = 0xFFFF                               // MaxBufferSize (64KB)
		words[5] = 0x0000                               // MaxRawSize low
		words[6] = 0x0001                               // MaxRawSize high (64KB)
		words[7] = 0                                    // SessionKey low
		words[8] = 0                                    // SessionKey high
		words[9] = 0xe3fd                               // Capabilities low
		words[10] = 0x8000                              // Capabilities high (EXTENDED_SECURITY | UNICODE | LARGE_FILES | NT_SMBS | STATUS32)
		words[11] = uint16(nowFileTime & 0xFFFF)
		words[12] = uint16((nowFileTime >> 16) & 0xFFFF)
		words[13] = uint16((nowFileTime >> 32) & 0xFFFF)
		words[14] = uint16((nowFileTime >> 48) & 0xFFFF)
		words[15] = 0                                   // ServerTimeZone
		words[16] = 0                                   // EncryptionKeyLength
		return &respHdr, words, nil

	case SMBComSessionSetupAndX:
		respHdr.UID = 1
		words := []uint16{
			0x00FF, // AndXCommand = 0xFF (no secondary command), AndXReserved = 0
			0,      // AndXOffset
			1,      // Action = 1 (Logged in as GUEST)
		}
		// Return NativeOS and NativeLANMan ASCII strings
		nativeStrings := []byte("Unix\x00Blackhole NAS\x00WORKGROUP\x00")
		return &respHdr, words, nativeStrings

	case SMBComTreeConnectAndX:
		respHdr.TID = 1
		words := []uint16{
			0x00FF, // AndXCommand = 0xFF
			0,      // AndXOffset
			0x0001, // OptionalSupport
		}
		serviceStr := []byte("A:\x00") // Disk file share service
		return &respHdr, words, serviceStr

	case SMBComCheckDirectory:
		// Return success: directory exists
		return &respHdr, nil, nil

	case SMBComCreateDirectory:
		if len(reqBody) >= 3 {
			byteCount := int(binary.LittleEndian.Uint16(reqBody[1:3]))
			if byteCount > 1 && len(reqBody) >= 3+byteCount {
				dirPath := parseSMBPath(reqBody[3 : 3+byteCount])
				fullPath := filepath.Join(s.cfg.ShareDir, dirPath)
				_ = os.MkdirAll(fullPath, 0755)
			}
		}
		return &respHdr, nil, nil

	case SMBComNTCreateAndX:
		return s.handleSMB1NTCreate(s1State, respHdr, reqBody)

	case SMBComWriteAndX:
		return s.handleSMB1WriteAndX(s1State, respHdr, reqBody)

	case SMBComClose:
		if len(reqBody) >= 3 {
			fid := binary.LittleEndian.Uint16(reqBody[1:3])
			s1State.mu.Lock()
			if h, ok := s1State.openFiles[fid]; ok {
				if h.file != nil {
					_ = h.file.Sync()
					_ = h.file.Close()
				}
				delete(s1State.openFiles, fid)
			}
			s1State.mu.Unlock()
		}
		return &respHdr, nil, nil

	case SMBComTransaction2:
		return s.handleSMB1Transaction2(respHdr, reqBody)

	default:
		// For unhandled commands, return success with empty body to allow probe to continue
		return &respHdr, nil, nil
	}
}

func (s *Server) handleSMB1NTCreate(s1State *smb1ConnState, respHdr SMB1Header, reqBody []byte) (*SMB1Header, []uint16, []byte) {
	// NT_CREATE_ANDX Request: WordCount is usually 24 (48 bytes)
	if len(reqBody) < 49 {
		return &respHdr, nil, nil
	}

	nameLen := int(binary.LittleEndian.Uint16(reqBody[5:7]))
	createDisposition := binary.LittleEndian.Uint32(reqBody[33:37])
	createOptions := binary.LittleEndian.Uint32(reqBody[37:41])

	isDir := (createOptions & 0x00000001) != 0

	byteCountOffset := 1 + 24*2
	var fileName string
	if len(reqBody) >= byteCountOffset+2 {
		byteCount := int(binary.LittleEndian.Uint16(reqBody[byteCountOffset : byteCountOffset+2]))
		nameStart := byteCountOffset + 2
		if len(reqBody) >= nameStart+byteCount && byteCount > 0 {
			nameBytes := reqBody[nameStart : nameStart+nameLen]
			fileName = parseSMBPath(nameBytes)
		}
	}

	fullPath := filepath.Join(s.cfg.ShareDir, fileName)

	s1State.mu.Lock()
	fid := s1State.nextFID
	s1State.nextFID++

	var f *os.File
	var err error

	if isDir {
		_ = os.MkdirAll(fullPath, 0755)
		s1State.openFiles[fid] = &smb1FileHandle{path: fullPath, isDir: true}
	} else {
		_ = os.MkdirAll(filepath.Dir(fullPath), 0755)
		flag := os.O_RDWR | os.O_CREATE
		if createDisposition == 5 { // FILE_OVERWRITE_IF
			flag |= os.O_TRUNC
		}
		f, err = os.OpenFile(fullPath, flag, 0644)
		if err == nil {
			s1State.openFiles[fid] = &smb1FileHandle{file: f, path: fullPath, isDir: false}
		}
	}
	s1State.mu.Unlock()

	// Response words (WordCount = 34 or 42)
	words := make([]uint16, 34)
	words[0] = 0x00FF // AndXCommand = 0xFF
	words[1] = 0      // AndXOffset
	words[2] = 0      // OpLockLevel
	words[3] = fid    // FID
	words[4] = 1      // CreateAction = FILE_OPENED / FILE_CREATED

	var fileLen uint64
	var fileAttr uint32 = 0x20 // FILE_ATTRIBUTE_ARCHIVE
	if isDir {
		fileAttr = 0x10 // DIRECTORY
	} else if f != nil {
		if fi, fiErr := f.Stat(); fiErr == nil {
			fileLen = uint64(fi.Size())
		}
	}

	words[15] = uint16(fileLen & 0xFFFF)
	words[16] = uint16((fileLen >> 16) & 0xFFFF)
	words[19] = uint16(fileAttr & 0xFFFF)
	words[20] = uint16((fileAttr >> 16) & 0xFFFF)

	return &respHdr, words, nil
}

func (s *Server) handleSMB1WriteAndX(s1State *smb1ConnState, respHdr SMB1Header, reqBody []byte) (*SMB1Header, []uint16, []byte) {
	if len(reqBody) < 25 {
		return &respHdr, nil, nil
	}

	fid := binary.LittleEndian.Uint16(reqBody[5:7])
	offsetLow := binary.LittleEndian.Uint32(reqBody[7:11])
	dataLen := int(binary.LittleEndian.Uint16(reqBody[21:23]))
	dataOffset := int(binary.LittleEndian.Uint16(reqBody[23:25]))

	var written int
	s1State.mu.Lock()
	h, ok := s1State.openFiles[fid]
	if ok && h.file != nil {
		reqOffset := dataOffset
		if reqOffset >= 32 {
			reqOffset -= 32
		}
		if reqOffset < len(reqBody) {
			end := reqOffset + dataLen
			if end > len(reqBody) {
				end = len(reqBody)
			}
			chunk := reqBody[reqOffset:end]
			w, err := h.file.WriteAt(chunk, int64(offsetLow))
			if err == nil {
				written = w
			}
		}
	}
	s1State.mu.Unlock()

	words := make([]uint16, 6)
	words[0] = 0x00FF // AndXCommand
	words[1] = 0      // AndXOffset
	words[2] = uint16(written & 0xFFFF) // CountLow
	words[3] = 0      // Remaining
	words[4] = 0      // CountHigh
	words[5] = 0      // Reserved

	return &respHdr, words, nil
}

func (s *Server) handleSMB1Transaction2(respHdr SMB1Header, reqBody []byte) (*SMB1Header, []uint16, []byte) {
	// Standard Transaction2 Success Response (WordCount = 10)
	words := make([]uint16, 10)
	words[0] = 0  // TotalParameterCount
	words[1] = 0  // TotalDataCount
	words[2] = 0  // Reserved
	words[3] = 0  // ParameterCount
	words[4] = 56 // ParameterOffset
	words[5] = 0  // ParameterDisplacement
	words[6] = 0  // DataCount
	words[7] = 56 // DataOffset
	words[8] = 0  // DataDisplacement
	words[9] = 0  // SetupCount

	return &respHdr, words, nil
}

func parseSMB1Dialects(reqBody []byte) []string {
	if len(reqBody) < 3 {
		return nil
	}
	wordCount := int(reqBody[0])
	byteCountOffset := 1 + wordCount*2
	if len(reqBody) < byteCountOffset+2 {
		return nil
	}

	byteCount := int(binary.LittleEndian.Uint16(reqBody[byteCountOffset : byteCountOffset+2]))
	data := reqBody[byteCountOffset+2:]
	if len(data) > byteCount {
		data = data[:byteCount]
	}

	var dialects []string
	for len(data) > 0 {
		if data[0] == 0x02 { // Dialect format marker
			data = data[1:]
			nullIdx := bytes.IndexByte(data, 0x00)
			if nullIdx >= 0 {
				dialects = append(dialects, string(data[:nullIdx]))
				data = data[nullIdx+1:]
			} else {
				dialects = append(dialects, string(data))
				break
			}
		} else {
			data = data[1:]
		}
	}
	return dialects
}

func parseSMBPath(b []byte) string {
	// Check if UTF-16LE or ASCII
	if len(b) >= 2 && b[1] == 0 {
		u16 := make([]uint16, len(b)/2)
		for i := 0; i < len(u16); i++ {
			u16[i] = binary.LittleEndian.Uint16(b[i*2 : i*2+2])
		}
		var clean strings.Builder
		for _, r := range u16 {
			if r == 0 {
				break
			}
			clean.WriteRune(rune(r))
		}
		raw := clean.String()
		raw = strings.ReplaceAll(raw, "\\", "/")
		return strings.TrimPrefix(raw, "/")
	}

	raw := string(bytes.TrimRight(b, "\x00"))
	raw = strings.ReplaceAll(raw, "\\", "/")
	return strings.TrimPrefix(raw, "/")
}

func (s *Server) sendSMB1Packet(conn net.Conn, hdr SMB1Header, words []uint16, bytesArea []byte) {
	buf := new(bytes.Buffer)
	_ = binary.Write(buf, binary.LittleEndian, hdr)

	// Write WordCount + Words
	buf.WriteByte(byte(len(words)))
	for _, w := range words {
		var wBytes [2]byte
		binary.LittleEndian.PutUint16(wBytes[:], w)
		buf.Write(wBytes[:])
	}

	// Write ByteCount + BytesArea
	var bCountBytes [2]byte
	binary.LittleEndian.PutUint16(bCountBytes[:], uint16(len(bytesArea)))
	buf.Write(bCountBytes[:])
	if len(bytesArea) > 0 {
		buf.Write(bytesArea)
	}

	packetLen := buf.Len()
	netbiosHdr := []byte{
		0x00,
		byte(packetLen >> 16),
		byte(packetLen >> 8),
		byte(packetLen),
	}

	_, _ = conn.Write(netbiosHdr)
	_, _ = conn.Write(buf.Bytes())
}
