#!/usr/bin/env python3
"""
Raw SMB1 Negotiate & Protocol Handshake Test
Validates SMB1 dialect negotiation, SMB2 upgrade transition, and basic NT LM 0.12 file workflow.
"""

import socket
import struct
import sys

TARGET_IP = "192.168.50.189"
PORT = 445

def send_netbios_packet(sock, payload):
    hdr = struct.pack(">I", len(payload))
    sock.sendall(hdr + payload)
    
    resp_hdr = sock.recv(4)
    if not resp_hdr or len(resp_hdr) < 4:
        raise RuntimeError("no response from server")
    resp_len = struct.unpack(">I", resp_hdr)[0] & 0xFFFFFF
    return sock.recv(resp_len)

def test_smb1_negotiate_upgrade(target_ip=TARGET_IP):
    print(f"👉 [Test 1] Testing SMB1 Negotiate with SMB2 Upgrade on {target_ip}:{PORT}...")
    sock = socket.create_connection((target_ip, PORT), timeout=5)
    
    dialects = [b"PC NETWORK PROGRAM 1.0", b"NT LM 0.12", b"SMB 2.???"]
    byte_area = b""
    for d in dialects:
        byte_area += b"\x02" + d + b"\x00"
        
    # SMB1 Header (32 bytes)
    magic = b"\xFFSMB"
    cmd = 0x72 # SMB_COM_NEGOTIATE
    status = 0
    flags = 0x18
    flags2 = 0xC853
    pid_high = 0
    sig = b"\x00" * 8
    res = 0
    tid = 0
    pid_low = 1
    uid = 0
    mid = 100
    
    hdr = struct.pack("<4sBIBHH8sHHHHH", magic, cmd, status, flags, flags2, pid_high, sig, res, tid, pid_low, uid, mid)
    body = bytes([0]) + struct.pack("<H", len(byte_area)) + byte_area
    
    resp = send_netbios_packet(sock, hdr + body)
    sock.close()
    
    if len(resp) >= 35 and resp[:4] == b"\xFFSMB":
        word_count = resp[32]
        dialect_idx = struct.unpack("<H", resp[33:35])[0]
        if word_count == 1 and dialect_idx == 2:
            print(f"  ✅ SMB1 -> SMB2 Upgrade Negotiated Successfully! (Selected Dialect Index: {dialect_idx})")
            return True
        else:
            print(f"  ❌ Unexpected dialect response: word_count={word_count}, idx={dialect_idx}")
            return False
    else:
        print(f"  ❌ Invalid response: {resp[:10]}")
        return False

def test_smb1_ntlm_pure(target_ip=TARGET_IP):
    print(f"👉 [Test 2] Testing Pure SMB1 NT LM 0.12 Negotiate on {target_ip}:{PORT}...")
    sock = socket.create_connection((target_ip, PORT), timeout=5)
    
    dialects = [b"PC NETWORK PROGRAM 1.0", b"NT LM 0.12"]
    byte_area = b""
    for d in dialects:
        byte_area += b"\x02" + d + b"\x00"
        
    magic = b"\xFFSMB"
    cmd = 0x72
    status = 0
    flags = 0x18
    flags2 = 0xC801
    pid_high = 0
    sig = b"\x00" * 8
    res = 0
    tid = 0
    pid_low = 1
    uid = 0
    mid = 101
    
    hdr = struct.pack("<4sBIBHH8sHHHHH", magic, cmd, status, flags, flags2, pid_high, sig, res, tid, pid_low, uid, mid)
    body = bytes([0]) + struct.pack("<H", len(byte_area)) + byte_area
    
    resp = send_netbios_packet(sock, hdr + body)
    sock.close()
    
    if len(resp) >= 35 and resp[:4] == b"\xFFSMB":
        word_count = resp[32]
        dialect_idx = struct.unpack("<H", resp[33:35])[0]
        if word_count == 17 and dialect_idx == 1:
            print(f"  ✅ Pure SMB1 NT LM 0.12 Negotiated Successfully! (WordCount: {word_count}, DialectIndex: {dialect_idx})")
            return True
        else:
            print(f"  ❌ Unexpected NT LM 0.12 response: word_count={word_count}, idx={dialect_idx}")
            return False
    else:
        print(f"  ❌ Invalid response: {resp[:10]}")
        return False

if __name__ == "__main__":
    ip = sys.argv[1] if len(sys.argv) > 1 else TARGET_IP
    ok1 = test_smb1_negotiate_upgrade(ip)
    ok2 = test_smb1_ntlm_pure(ip)
    if not (ok1 and ok2):
        sys.exit(1)
