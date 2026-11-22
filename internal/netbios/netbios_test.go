package netbios

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func TestNetBIOSEncodeDecode(t *testing.T) {
	name := "SPACEMIT-K1"
	suffix := byte(0x20) // File Server service

	encoded := EncodeNetBIOSName(name, suffix)
	if len(encoded) != 32 {
		t.Fatalf("expected 32 bytes encoded, got %d", len(encoded))
	}

	decodedName, decodedSuffix, err := DecodeNetBIOSName(encoded)
	if err != nil {
		t.Fatalf("unexpected error decoding: %v", err)
	}

	if decodedName != name {
		t.Errorf("expected name %q, got %q", name, decodedName)
	}
	if decodedSuffix != suffix {
		t.Errorf("expected suffix 0x%02X, got 0x%02X", suffix, decodedSuffix)
	}
}

func TestNetBIOSWildcardQuery(t *testing.T) {
	srv := NewServer(nil)
	srv.localIP = net.ParseIP("192.168.50.189").To4()
	srv.hostnames = []string{"SPACEMIT-K1"}

	// Build a wildcard query for "*"
	txID := uint16(0x1234)
	encodedWildcard := EncodeNetBIOSName("*", 0x00)

	query := make([]byte, 12+1+32+1+4)
	binary.BigEndian.PutUint16(query[0:2], txID)
	binary.BigEndian.PutUint16(query[2:4], 0x0000) // Standard Query
	binary.BigEndian.PutUint16(query[4:6], 1)      // QDCount = 1

	query[12] = 32
	copy(query[13:13+32], encodedWildcard)
	query[45] = 0x00
	binary.BigEndian.PutUint16(query[46:48], TypeNB)
	binary.BigEndian.PutUint16(query[48:50], ClassIN)

	resp := srv.HandlePacket(query)
	if len(resp) == 0 {
		t.Fatalf("expected response for wildcard query, got nil")
	}

	// Verify response header
	respTxID := binary.BigEndian.Uint16(resp[0:2])
	if respTxID != txID {
		t.Errorf("expected TxID 0x%04X, got 0x%04X", txID, respTxID)
	}

	flags := binary.BigEndian.Uint16(resp[2:4])
	if (flags & FlagResponse) == 0 {
		t.Errorf("expected response flag set, got 0x%04X", flags)
	}

	anCount := binary.BigEndian.Uint16(resp[6:8])
	if anCount != 1 {
		t.Errorf("expected ANCount = 1, got %d", anCount)
	}

	// IP address is at the last 4 bytes
	respIP := resp[len(resp)-4:]
	if !bytes.Equal(respIP, []byte{192, 168, 50, 189}) {
		t.Errorf("expected IP 192.168.50.189, got %v", respIP)
	}
}

func TestNetBIOSSpecificNameQuery(t *testing.T) {
	srv := NewServer(nil)
	srv.localIP = net.ParseIP("192.168.50.189").To4()
	srv.hostnames = []string{"SPACEMIT-K1"}

	// Query SPACEMIT-K1
	txID := uint16(0x5678)
	encoded := EncodeNetBIOSName("SPACEMIT-K1", 0x20)

	query := make([]byte, 12+1+32+1+4)
	binary.BigEndian.PutUint16(query[0:2], txID)
	binary.BigEndian.PutUint16(query[2:4], 0x0000)
	binary.BigEndian.PutUint16(query[4:6], 1)

	query[12] = 32
	copy(query[13:13+32], encoded)
	query[45] = 0x00
	binary.BigEndian.PutUint16(query[46:48], TypeNB)
	binary.BigEndian.PutUint16(query[48:50], ClassIN)

	resp := srv.HandlePacket(query)
	if len(resp) == 0 {
		t.Fatalf("expected response for matching hostname, got nil")
	}

	// Query UNKNOWN-HOST -> should return nil
	queryUnknown := make([]byte, 12+1+32+1+4)
	copy(queryUnknown, query)
	copy(queryUnknown[13:13+32], EncodeNetBIOSName("UNKNOWN-HOST", 0x20))

	respUnknown := srv.HandlePacket(queryUnknown)
	if len(respUnknown) != 0 {
		t.Errorf("expected nil response for unknown host, got %d bytes", len(respUnknown))
	}
}

func TestNetBIOSNodeStatusQuery(t *testing.T) {
	srv := NewServer(nil)
	srv.localIP = net.ParseIP("192.168.31.253").To4()
	srv.hostnames = []string{"DOMOUR-COPILOT-8758"}

	txID := uint16(0x9ABC)
	encodedWildcard := EncodeNetBIOSName("*", 0x00)

	query := make([]byte, 12+1+32+1+4)
	binary.BigEndian.PutUint16(query[0:2], txID)
	binary.BigEndian.PutUint16(query[2:4], 0x0000)
	binary.BigEndian.PutUint16(query[4:6], 1)

	query[12] = 32
	copy(query[13:13+32], encodedWildcard)
	query[45] = 0x00
	binary.BigEndian.PutUint16(query[46:48], TypeNBSTAT)
	binary.BigEndian.PutUint16(query[48:50], ClassIN)

	resp := srv.HandlePacket(query)
	if len(resp) == 0 {
		t.Fatalf("expected response for NBSTAT query, got nil")
	}

	respTxID := binary.BigEndian.Uint16(resp[0:2])
	if respTxID != txID {
		t.Errorf("expected TxID 0x%04X, got 0x%04X", txID, respTxID)
	}

	// Verify RR Type is TypeNBSTAT
	rrOffset := 12 + 34
	rrType := binary.BigEndian.Uint16(resp[rrOffset : rrOffset+2])
	if rrType != TypeNBSTAT {
		t.Errorf("expected TypeNBSTAT (0x0021), got 0x%04X", rrType)
	}

	numNames := resp[rrOffset+10]
	if numNames < 2 {
		t.Errorf("expected at least 2 names, got %d", numNames)
	}
}

func TestHostAnnouncementPacket(t *testing.T) {
	packet := buildHostAnnouncementPacket("TEST-NAS", "WORKGROUP", net.ParseIP("192.168.31.253"))
	if len(packet) == 0 {
		t.Fatalf("expected non-empty announcement packet")
	}

	// First byte must be 0x11 (Direct Unique/Broadcast Datagram)
	if packet[0] != 0x11 {
		t.Errorf("expected DGM Type 0x11, got 0x%02X", packet[0])
	}

	// Contains \MAILSLOT\BROWSE
	if !bytes.Contains(packet, []byte("\\MAILSLOT\\BROWSE")) {
		t.Errorf("announcement does not contain mailslot browse name")
	}

	// Contains TEST-NAS
	if !bytes.Contains(packet, []byte("TEST-NAS")) {
		t.Errorf("announcement does not contain server name")
	}
}

func TestXiaomiCameraWildcardQuery(t *testing.T) {
	srv := NewServer(nil)
	srv.localIP = net.ParseIP("192.168.31.253").To4()
	srv.hostnames = []string{"DOMOUR-COPILOT-8758", "DOMOUR-NAS"}

	// Actual Xiaomi camera query captured from wire:
	// CKAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA (wildcard * followed by 15 null bytes)
	encodedWildcard := []byte("CKAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	txID := uint16(0xE727)

	query := make([]byte, 12+1+32+1+4)
	binary.BigEndian.PutUint16(query[0:2], txID)
	binary.BigEndian.PutUint16(query[2:4], 0x0000)
	binary.BigEndian.PutUint16(query[4:6], 1)

	query[12] = 32
	copy(query[13:13+32], encodedWildcard)
	query[45] = 0x00
	binary.BigEndian.PutUint16(query[46:48], TypeNB)
	binary.BigEndian.PutUint16(query[48:50], ClassIN)

	resp := srv.HandlePacket(query)
	if len(resp) == 0 {
		t.Fatalf("expected response for Xiaomi camera null-padded wildcard query, got nil")
	}

	respTxID := binary.BigEndian.Uint16(resp[0:2])
	if respTxID != txID {
		t.Errorf("expected TxID 0x%04X, got 0x%04X", txID, respTxID)
	}

	respIP := resp[len(resp)-4:]
	if !bytes.Equal(respIP, []byte{192, 168, 31, 253}) {
		t.Errorf("expected IP 192.168.31.253, got %v", respIP)
	}
}
