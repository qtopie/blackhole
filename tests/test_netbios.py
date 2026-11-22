#!/usr/bin/env python3
"""
NetBIOS Name Service (NBNS) UDP 137 Probe Test
Tests Name Query Request and Positive Name Query Response against Blackhole server.
"""

import socket
import struct
import sys

TARGET_IP = "192.168.50.189"
PORT = 137

def encode_netbios_name(name, suffix=0x20):
    name = name.upper()[:15].ljust(15, ' ') + chr(suffix)
    encoded = []
    for char in name:
        b = ord(char)
        encoded.append(chr((b >> 4) + ord('A')))
        encoded.append(chr((b & 0x0F) + ord('A')))
    return ''.join(encoded)

def test_netbios_query(target_ip=TARGET_IP, query_name="*"):
    print(f"👉 Testing NetBIOS Name Service on {target_ip}:{PORT} (Query: {query_name})...")
    
    encoded = encode_netbios_name(query_name, suffix=0x00 if query_name == "*" else 0x20)
    
    tx_id = 0x4321
    flags = 0x0000 # Standard Query
    qd_count = 1
    an_count = 0
    ns_count = 0
    ar_count = 0
    
    header = struct.pack(">HHHHHH", tx_id, flags, qd_count, an_count, ns_count, ar_count)
    
    # Question: length 32 + encoded name + null terminator + type NB (0x0020) + class IN (0x0001)
    question = bytes([32]) + encoded.encode('ascii') + b"\x00" + struct.pack(">HH", 0x0020, 0x0001)
    
    packet = header + question
    
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.settimeout(3.0)
    
    try:
        sock.sendto(packet, (target_ip, PORT))
        resp, addr = sock.recvfrom(1024)
    except socket.timeout:
        print(f"❌ NetBIOS query timed out on {target_ip}:{PORT}")
        sock.close()
        return False
    except Exception as e:
        print(f"❌ NetBIOS query failed: {e}")
        sock.close()
        return False
    finally:
        sock.close()

    if len(resp) < 56:
        print(f"❌ Response too short: {len(resp)} bytes")
        return False

    resp_tx_id, resp_flags, r_qd, r_an = struct.unpack(">HHHH", resp[0:8])
    if resp_tx_id != tx_id:
        print(f"❌ TxID mismatch: expected 0x{tx_id:04X}, got 0x{resp_tx_id:04X}")
        return False

    if (resp_flags & 0x8000) == 0:
        print("❌ Not a response packet")
        return False

    # Extract IP address from last 4 bytes
    resolved_ip = socket.inet_ntoa(resp[-4:])
    print(f"✅ NetBIOS Response Verified! Resolved IP: {resolved_ip}, ANCount: {r_an}")
    return True

if __name__ == "__main__":
    ip = sys.argv[1] if len(sys.argv) > 1 else TARGET_IP
    ok = test_netbios_query(ip, "*")
    if not ok:
        sys.exit(1)
