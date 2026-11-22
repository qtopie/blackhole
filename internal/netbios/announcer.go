package netbios

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"os"
	"strings"
	"time"
)

// StartAnnouncer periodically sends NetBIOS Host Announcement datagrams (UDP 138)
// so all SMB browsers, cameras, and Windows machines on the LAN automatically
// discover this node in their Browse List without waiting for queries.
func (s *Server) StartAnnouncer(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	s.broadcastHostAnnouncement()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.broadcastHostAnnouncement()
		}
	}
}

func (s *Server) broadcastHostAnnouncement() {
	hostname := "DOMOUR-NAS"
	if len(s.hostnames) > 0 {
		hostname = s.hostnames[0]
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		hostname = strings.ToUpper(strings.TrimSpace(h))
	}
	if len(hostname) > 15 {
		hostname = hostname[:15]
	}

	packet := buildHostAnnouncementPacket(hostname, "WORKGROUP", s.localIP)
	if len(packet) == 0 {
		return
	}

	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{
		IP:   net.IPv4bcast,
		Port: 138,
	})
	if err != nil {
		return
	}
	defer conn.Close()

	_, _ = conn.Write(packet)

	// Also broadcast to subnet broadcast if known
	if s.localIP != nil {
		subBcast := make(net.IP, len(s.localIP))
		copy(subBcast, s.localIP)
		subBcast[3] = 255
		subConn, err := net.DialUDP("udp4", nil, &net.UDPAddr{
			IP:   subBcast,
			Port: 138,
		})
		if err == nil {
			defer subConn.Close()
			_, _ = subConn.Write(packet)
		}
	}
}

func buildHostAnnouncementPacket(serverName, workgroup string, localIP net.IP) []byte {
	serverNamePadded := make([]byte, 16)
	copy(serverNamePadded, strings.ToUpper(serverName))
	for i := len(serverName); i < 15; i++ {
		serverNamePadded[i] = ' '
	}
	serverNamePadded[15] = 0x20 // File server

	srcNameEncoded := EncodeNetBIOSName(serverName, 0x00)
	dstNameEncoded := EncodeNetBIOSName(workgroup, 0x1D) // Master browser

	ip4 := localIP.To4()
	if ip4 == nil {
		ip4 = net.IPv4(127, 0, 0, 1).To4()
	}

	// Browser Frame (MS-BRWS HostAnnouncement)
	// Opcode 0x01 = HostAnnouncement
	// UpdateCount = 1
	// Periodicity = 120000 ms (2 minutes)
	// ServerName = 16 bytes (null padded)
	// OSMajor = 4, OSMinor = 9
	// ServerType = 0x00001003 (SV_TYPE_WORKSTATION | SV_TYPE_SERVER | SV_TYPE_NT)
	// Comment = "Blackhole NAS" + \x00
	comment := "Blackhole NAS\x00"
	browsePayload := make([]byte, 1+1+4+16+1+1+4+4+len(comment))
	browsePayload[0] = 0x01 // HostAnnouncement
	browsePayload[1] = 0x01 // UpdateCount
	binary.LittleEndian.PutUint32(browsePayload[2:6], 120000) // Periodicity
	copy(browsePayload[6:22], []byte(strings.ToUpper(serverName)))
	browsePayload[22] = 4 // OSMajor
	browsePayload[23] = 9 // OSMinor
	binary.LittleEndian.PutUint32(browsePayload[24:28], 0x00001003) // ServerType: Workstation, Server, NT
	binary.LittleEndian.PutUint32(browsePayload[28:32], 0x00000000) // Browser protocol version
	copy(browsePayload[32:], []byte(comment))

	// SMB MailSlot write structure
	mailslotName := []byte("\\MAILSLOT\\BROWSE\x00")
	smbPayload := new(bytes.Buffer)

	// SMB Header (32 bytes)
	smbHdr := make([]byte, 32)
	copy(smbHdr[0:4], []byte{0xFF, 'S', 'M', 'B'})
	smbHdr[4] = 0x25 // SMB_COM_TRANSACTION
	// Flags & Flags2
	smbHdr[9] = 0x00
	binary.LittleEndian.PutUint16(smbHdr[10:12], 0x0000)
	smbPayload.Write(smbHdr)

	// SMB_COM_TRANSACTION WordCount = 17
	words := make([]uint16, 17)
	words[0] = 0                                       // TotalParameterCount
	words[1] = uint16(len(browsePayload))              // TotalDataCount
	words[2] = 0                                       // MaxParameterCount
	words[3] = 0                                       // MaxDataCount
	words[4] = 0                                       // MaxSetupCount
	words[5] = 0                                       // Reserved
	words[6] = 0                                       // Flags
	words[7] = 0                                       // Timeout
	words[8] = 0                                       // Reserved2
	words[9] = 0                                       // ParameterCount
	words[10] = 0                                      // ParameterOffset
	words[11] = uint16(len(browsePayload))             // DataCount
	// DataOffset from start of SMB header (32 + 1 + 17*2 + 2 + len(mailslotName) + 3*2)
	dataOffset := 32 + 1 + 34 + 2 + len(mailslotName) + 6
	words[12] = uint16(dataOffset)                     // DataOffset
	words[13] = 3                                      // SetupCount
	words[14] = 0x0001                                 // Class 1 (MailSlot Write)
	words[15] = 0                                      // Priority
	words[16] = 2                                      // Class (Unreliable)

	smbPayload.WriteByte(17)
	for _, w := range words {
		var wb [2]byte
		binary.LittleEndian.PutUint16(wb[:], w)
		smbPayload.Write(wb[:])
	}

	// ByteCount + MailSlot Name + Browse Payload
	byteCount := len(mailslotName) + len(browsePayload)
	var bc [2]byte
	binary.LittleEndian.PutUint16(bc[:], uint16(byteCount))
	smbPayload.Write(bc[:])
	smbPayload.Write(mailslotName)
	smbPayload.Write(browsePayload)

	smbBytes := smbPayload.Bytes()

	// NetBIOS Datagram Header (14 bytes)
	// Type 0x11 = Direct Unique / Broadcast Datagram
	// Flags 0x02 = First fragment
	// DGM_ID 0x1234
	// Source IP 4 bytes
	// Source Port 138
	// DGM_Length 2 bytes
	// PacketOffset 0
	dgmTotalLen := 14 + (1 + 32 + 1) + (1 + 32 + 1) + len(smbBytes)
	packet := make([]byte, dgmTotalLen)

	packet[0] = 0x11 // Direct Broadcast Datagram
	packet[1] = 0x02 // Flags
	binary.BigEndian.PutUint16(packet[2:4], 0x1234) // DGM_ID
	copy(packet[4:8], ip4)
	binary.BigEndian.PutUint16(packet[8:10], 138) // Source Port
	binary.BigEndian.PutUint16(packet[10:12], uint16(dgmTotalLen-14)) // DGM_Length
	binary.BigEndian.PutUint16(packet[12:14], 0) // PacketOffset

	offset := 14
	packet[offset] = 32
	copy(packet[offset+1:offset+1+32], srcNameEncoded)
	packet[offset+1+32] = 0
	offset += 34

	packet[offset] = 32
	copy(packet[offset+1:offset+1+32], dstNameEncoded)
	packet[offset+1+32] = 0
	offset += 34

	copy(packet[offset:], smbBytes)
	return packet
}
