package netbios

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/qtopie/blackhole/internal/config"
)

const (
	DefaultNBPort = 137

	// NetBIOS Header Flags
	FlagResponse      uint16 = 0x8000
	FlagAuthoritative uint16 = 0x0400
	FlagRecursionDes  uint16 = 0x0100

	// NetBIOS Types & Classes
	TypeNB     uint16 = 0x0020
	TypeNBSTAT uint16 = 0x0021
	ClassIN    uint16 = 0x0001
)

// Server implements a lightweight NetBIOS Name Service (NBNS) UDP 137 responder.
type Server struct {
	cfg       *config.Config
	conn      *net.UDPConn
	localIP   net.IP
	hostnames []string
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
}

func NewServer(cfg *config.Config) *Server {
	return &Server{
		cfg: cfg,
	}
}

// EncodeNetBIOSName encodes a standard 1-15 char name + 1-byte suffix into
// 32-byte RFC 1001/1002 first-level encoded representation.
func EncodeNetBIOSName(name string, suffix byte) []byte {
	raw := make([]byte, 16)
	copy(raw, strings.ToUpper(name))
	for i := len(name); i < 15; i++ {
		raw[i] = ' '
	}
	raw[15] = suffix

	encoded := make([]byte, 32)
	for i := 0; i < 16; i++ {
		b := raw[i]
		encoded[i*2] = (b >> 4) + 'A'
		encoded[i*2+1] = (b & 0x0F) + 'A'
	}
	return encoded
}

// DecodeNetBIOSName decodes a 32-byte RFC 1001/1002 representation into
// a clean ASCII name and 1-byte suffix.
func DecodeNetBIOSName(encoded []byte) (string, byte, error) {
	if len(encoded) < 32 {
		return "", 0, fmt.Errorf("encoded name too short: %d", len(encoded))
	}
	raw := make([]byte, 16)
	for i := 0; i < 16; i++ {
		c1 := encoded[i*2]
		c2 := encoded[i*2+1]
		if c1 < 'A' || c1 > 'P' || c2 < 'A' || c2 > 'P' {
			return "", 0, fmt.Errorf("invalid NetBIOS character at index %d", i*2)
		}
		raw[i] = ((c1 - 'A') << 4) | (c2 - 'A')
	}
	name := strings.TrimRight(string(raw[:15]), " \x00")
	return name, raw[15], nil
}

// Start begins listening for NetBIOS Name Query UDP broadcasts on port 137.
func (s *Server) Start() error {
	addr, err := net.ResolveUDPAddr("udp4", fmt.Sprintf(":%d", DefaultNBPort))
	if err != nil {
		return fmt.Errorf("resolve NetBIOS addr: %w", err)
	}

	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return fmt.Errorf("bind NetBIOS UDP :%d: %w", DefaultNBPort, err)
	}
	s.conn = conn

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	go s.StartAnnouncer(ctx)

	// Cache hostnames and preferred outbound LAN IP
	s.initHostnames()
	s.initLocalIP()

	slog.Info("📡 NetBIOS Name Service (NBNS) listening", "port", DefaultNBPort, "hostnames", s.hostnames, "ip", s.localIP)

	buf := make([]byte, 1024)
	for {
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			slog.Warn("NetBIOS read error", "err", err)
			continue
		}

		targetIP := s.resolveLocalIPFor(remoteAddr.IP)
		if resp := s.handlePacketWithIP(buf[:n], targetIP); len(resp) > 0 {
			_, _ = conn.WriteToUDP(resp, remoteAddr)
		}
	}
}

// HandlePacket processes an incoming NetBIOS packet and returns a response if matched.
func (s *Server) HandlePacket(packet []byte) []byte {
	return s.handlePacketWithIP(packet, s.localIP)
}

func (s *Server) handlePacketWithIP(packet []byte, targetIP net.IP) []byte {
	// Minimum header (12 bytes) + 1 question (at least 34 bytes for name + 4 bytes for type/class)
	if len(packet) < 50 {
		return nil
	}

	txID := binary.BigEndian.Uint16(packet[0:2])
	flags := binary.BigEndian.Uint16(packet[2:4])
	qdCount := binary.BigEndian.Uint16(packet[4:6])

	// Must be a Query (Opcode=0, not response)
	if (flags&FlagResponse) != 0 || qdCount == 0 {
		return nil
	}

	// Read Question Name (offset 12)
	nameLen := int(packet[12])
	if nameLen != 32 || len(packet) < 13+32+1+4 {
		return nil
	}

	encodedName := packet[13 : 13+32]
	// byte 45 must be 0 (null terminator)
	if packet[45] != 0 {
		return nil
	}

	qType := binary.BigEndian.Uint16(packet[46:48])
	qClass := binary.BigEndian.Uint16(packet[48:50])
	if qClass != ClassIN {
		return nil
	}

	name, _, err := DecodeNetBIOSName(encodedName)
	if err != nil {
		return nil
	}

	slog.Info("🔍 NetBIOS Query", "name", name, "type", fmt.Sprintf("0x%04X", qType), "targetIP", targetIP)

	if qType == TypeNBSTAT {
		qClean := strings.Trim(name, " \x00\t\r\n")
		if qClean == "*" || strings.HasPrefix(qClean, "*") || s.matchesHostname(name) {
			return s.buildNodeStatusResponse(txID, packet[12:46])
		}
		return nil
	}

	if qType != TypeNB {
		return nil
	}

	if !s.matchesHostname(name) {
		slog.Debug("NetBIOS name not matched", "name", name)
		return nil
	}

	slog.Info("✅ NetBIOS Responding", "name", name, "ip", targetIP)
	return s.buildResponseWithIP(txID, packet[12:46], targetIP)
}

func (s *Server) resolveLocalIPFor(remote net.IP) net.IP {
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			// Must be UP and not Loopback
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				if ipnet, ok := a.(*net.IPNet); ok {
					if ip4 := ipnet.IP.To4(); ip4 != nil {
						if remote != nil && ipnet.Contains(remote) {
							return ip4
						}
					}
				}
			}
		}
	}
	return s.localIP
}

func (s *Server) matchesHostname(query string) bool {
	q := strings.ToUpper(strings.Trim(query, " \x00\t\r\n"))
	if q == "*" || q == "" || strings.HasPrefix(q, "*") {
		return true
	}
	for _, h := range s.hostnames {
		hUpper := strings.ToUpper(strings.TrimSpace(h))
		if q == hUpper {
			return true
		}
		if len(hUpper) > 15 && q == hUpper[:15] {
			return true
		}
		if len(q) > 15 && q[:15] == hUpper {
			return true
		}
	}
	// Common NAS and Router discovery names in smart home appliances (Xiaomi, Routers, etc.)
	commonAliases := []string{"XIAOMI", "MIWIFI", "ROUTER", "XIAOMIROUTER", "NAS", "STORAGE", "BLACKHOLE", "WORKGROUP", "SMB"}
	for _, alias := range commonAliases {
		if q == alias || strings.HasPrefix(q, alias) || strings.HasPrefix(alias, q) {
			return true
		}
	}
	return false
}

func (s *Server) buildResponse(txID uint16, rawQuestionName []byte) []byte {
	return s.buildResponseWithIP(txID, rawQuestionName, s.localIP)
}

func (s *Server) buildResponseWithIP(txID uint16, rawQuestionName []byte, ip net.IP) []byte {
	if ip == nil {
		ip = s.localIP
	}
	if ip == nil {
		ip = net.ParseIP("127.0.0.1")
	}
	ipv4 := ip.To4()
	if ipv4 == nil {
		ipv4 = net.IPv4(127, 0, 0, 1).To4()
	}

	// 12 bytes Header + Name (len(rawQuestionName)=34) + 10 bytes RR Header + 6 bytes RDATA
	resp := make([]byte, 12+len(rawQuestionName)+10+6)

	// Header
	binary.BigEndian.PutUint16(resp[0:2], txID)
	// Response + Authoritative + Recursion Desired (0x8500)
	binary.BigEndian.PutUint16(resp[2:4], FlagResponse|FlagAuthoritative|FlagRecursionDes)
	binary.BigEndian.PutUint16(resp[4:6], 0) // QDCount = 0
	binary.BigEndian.PutUint16(resp[6:8], 1) // ANCount = 1
	binary.BigEndian.PutUint16(resp[8:10], 0)
	binary.BigEndian.PutUint16(resp[10:12], 0)

	// Answer RR
	copy(resp[12:12+len(rawQuestionName)], rawQuestionName)
	offset := 12 + len(rawQuestionName)

	binary.BigEndian.PutUint16(resp[offset:offset+2], TypeNB)
	binary.BigEndian.PutUint16(resp[offset+2:offset+4], ClassIN)
	binary.BigEndian.PutUint32(resp[offset+4:offset+8], 300) // TTL 300s
	binary.BigEndian.PutUint16(resp[offset+8:offset+10], 6)  // RDataLen = 6 bytes

	offset += 10
	binary.BigEndian.PutUint16(resp[offset:offset+2], 0x0000) // Flags: Unique, B-node
	copy(resp[offset+2:offset+6], ipv4)

	return resp
}

func (s *Server) buildNodeStatusResponse(txID uint16, rawQuestionName []byte) []byte {
	hostname := "DOMOUR-NAS"
	if len(s.hostnames) > 0 {
		hostname = s.hostnames[0]
	}
	if len(hostname) > 15 {
		hostname = hostname[:15]
	}

	type nbName struct {
		name   string
		suffix byte
		flags  uint16
	}
	names := []nbName{
		{hostname, 0x00, 0x0400},
		{hostname, 0x20, 0x0400},
		{"WORKGROUP", 0x00, 0x8400},
		{"WORKGROUP", 0x1E, 0x8400},
	}

	numNames := byte(len(names))
	statsLen := 46
	rdLen := 1 + int(numNames)*18 + statsLen

	resp := make([]byte, 12+len(rawQuestionName)+10+rdLen)
	// Header
	binary.BigEndian.PutUint16(resp[0:2], txID)
	binary.BigEndian.PutUint16(resp[2:4], FlagResponse|FlagAuthoritative)
	binary.BigEndian.PutUint16(resp[4:6], 0) // QDCount
	binary.BigEndian.PutUint16(resp[6:8], 1) // ANCount
	binary.BigEndian.PutUint16(resp[8:10], 0)
	binary.BigEndian.PutUint16(resp[10:12], 0)

	// RR Header
	copy(resp[12:12+len(rawQuestionName)], rawQuestionName)
	offset := 12 + len(rawQuestionName)
	binary.BigEndian.PutUint16(resp[offset:offset+2], TypeNBSTAT)
	binary.BigEndian.PutUint16(resp[offset+2:offset+4], ClassIN)
	binary.BigEndian.PutUint32(resp[offset+4:offset+8], 0) // TTL 0
	binary.BigEndian.PutUint16(resp[offset+8:offset+10], uint16(rdLen))
	offset += 10

	// RDATA
	resp[offset] = numNames
	offset++

	for _, n := range names {
		padded := make([]byte, 15)
		copy(padded, []byte(strings.ToUpper(n.name)))
		for i := len(n.name); i < 15; i++ {
			padded[i] = ' '
		}
		copy(resp[offset:offset+15], padded)
		resp[offset+15] = n.suffix
		binary.BigEndian.PutUint16(resp[offset+16:offset+18], n.flags)
		offset += 18
	}

	// Statistics: 6-byte MAC + 40 zero bytes
	mac := getFirstHardwareAddr()
	copy(resp[offset:offset+6], mac)
	return resp
}

func getFirstHardwareAddr() []byte {
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if len(iface.HardwareAddr) == 6 && (iface.Flags&net.FlagLoopback) == 0 {
				return iface.HardwareAddr
			}
		}
	}
	return []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
}

func (s *Server) initHostnames() {
	var list []string
	if h, err := os.Hostname(); err == nil && h != "" {
		hClean := strings.ToUpper(strings.TrimSpace(h))
		list = append(list, hClean)
		if len(hClean) > 15 {
			list = append(list, hClean[:15])
		}
	}
	list = append(list, "SPACEMIT-K1", "MILKV-JUPITER", "DOMOUR-NAS", "BLACKHOLE", "DOMOUR-COPILOT-8758", "DOMOUR-COPILOT-", "MILKV-DUOS", "WORKGROUP", "XIAOMI", "MIWIFI", "ROUTER")
	s.hostnames = list
}

func (s *Server) initLocalIP() {
	// Try routing lookup via UDP dial first (works if default route is set)
	if dummy, err := net.Dial("udp", "114.114.114.114:53"); err == nil {
		defer dummy.Close()
		if localAddr, ok := dummy.LocalAddr().(*net.UDPAddr); ok {
			if ip4 := localAddr.IP.To4(); ip4 != nil && !ip4.IsLoopback() {
				s.localIP = ip4
				return
			}
		}
	}

	// Fallback to iterating interfaces that are actively UP
	ifaces, err := net.Interfaces()
	if err != nil {
		return
	}
	for _, iface := range ifaces {
		if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
				if ip4 := ipnet.IP.To4(); ip4 != nil {
					if ip4[0] == 192 && ip4[1] == 168 || ip4[0] == 10 || (ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) {
						s.localIP = ip4
						return
					}
					if s.localIP == nil {
						s.localIP = ip4
					}
				}
			}
		}
	}
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	conn := s.conn
	cancel := s.cancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if conn != nil {
		_ = conn.SetDeadline(time.Now().Add(50 * time.Millisecond))
		return conn.Close()
	}
	return nil
}
