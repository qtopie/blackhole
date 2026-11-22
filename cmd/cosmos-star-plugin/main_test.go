package main

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"testing"
)

func getFreePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	defer ln.Close()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func TestBlackholeSidecarLifecycle(t *testing.T) {
	ctx := context.Background()
	p := &blackholeSidecarPlugin{}

	if caps := p.Capabilities(); len(caps) != 1 || caps[0] != "lifecycle" {
		t.Fatalf("unexpected capabilities: %v", caps)
	}
	if ids := p.ModuleIDs(); len(ids) != 1 || ids[0] != "ext.nas.blackhole" {
		t.Fatalf("unexpected module IDs: %v", ids)
	}

	port := getFreePort(t)
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"share_dir":   t.TempDir(),
		"port":        port,
		"enable_smb":  false,
		"enable_nfs":  false,
		"enable_mdns": false,
	})

	if err := p.Provision(ctx, "ext.nas.blackhole", cfgJSON); err != nil {
		t.Fatalf("Provision failed: %v", err)
	}
	if err := p.Start(ctx, "ext.nas.blackhole"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		if err := p.Stop(ctx, "ext.nas.blackhole"); err != nil {
			t.Fatalf("Stop failed: %v", err)
		}
	}()

	epRaw, err := p.Dispatch(ctx, "ext.nas.blackhole", "get_nas_endpoints", nil)
	if err != nil {
		t.Fatalf("Dispatch get_nas_endpoints failed: %v", err)
	}
	var ep map[string]interface{}
	if err := json.Unmarshal(epRaw, &ep); err != nil {
		t.Fatalf("unmarshal endpoints: %v", err)
	}
	if _, ok := ep["webdav"]; !ok {
		t.Fatalf("expected webdav in endpoints: %v", ep)
	}

	pingRaw, err := p.Dispatch(ctx, "ext.nas.blackhole", "ping", nil)
	if err != nil {
		t.Fatalf("Dispatch ping failed: %v", err)
	}
	var pingResp map[string]interface{}
	if err := json.Unmarshal(pingRaw, &pingResp); err != nil || pingResp["status"] != "ok" {
		t.Fatalf("unexpected ping response: %s err=%v", string(pingRaw), err)
	}

	if _, err := p.Dispatch(ctx, "ext.nas.blackhole", "unknown_op", nil); err == nil {
		t.Fatal("expected error for unknown operation")
	}
}
