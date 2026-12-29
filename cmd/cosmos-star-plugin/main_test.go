package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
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
	if ids := p.ModuleIDs(); len(ids) != 1 || ids[0] != "rw.qtopie.cosmos.blackhole" {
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

	if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", cfgJSON); err != nil {
		t.Fatalf("Provision failed: %v", err)
	}
	if err := p.Start(ctx, "rw.qtopie.cosmos.blackhole"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		if err := p.Stop(ctx, "rw.qtopie.cosmos.blackhole"); err != nil {
			t.Fatalf("Stop failed: %v", err)
		}
	}()

	epRaw, err := p.Dispatch(ctx, "rw.qtopie.cosmos.blackhole", "get_nas_endpoints", nil)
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

	pingRaw, err := p.Dispatch(ctx, "rw.qtopie.cosmos.blackhole", "ping", nil)
	if err != nil {
		t.Fatalf("Dispatch ping failed: %v", err)
	}
	var pingResp map[string]interface{}
	if err := json.Unmarshal(pingRaw, &pingResp); err != nil || pingResp["status"] != "ok" {
		t.Fatalf("unexpected ping response: %s err=%v", string(pingRaw), err)
	}

	if _, err := p.Dispatch(ctx, "rw.qtopie.cosmos.blackhole", "unknown_op", nil); err == nil {
		t.Fatal("expected error for unknown operation")
	}
}

func TestBlackholeSidecarPlugin_LoadsPasswordFromSecretStore(t *testing.T) {
	ctx := context.Background()
	secrets := map[string]string{
		"c:blackhole_user":     "cluster-admin",
		"c:blackhole_password": "cluster-secret-password",
	}
	p := &blackholeSidecarPlugin{
		secretFetcher: func(_ context.Context, key string) (string, bool) {
			v, ok := secrets[key]
			return v, ok
		},
	}

	// 1. Loads from SecretStore when not explicitly provided in configJSON
	if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", nil); err != nil {
		t.Fatalf("Provision failed: %v", err)
	}
	if p.cfg.Username != "cluster-admin" || p.cfg.Password != "cluster-secret-password" {
		t.Fatalf("expected credentials from SecretStore, got user=%q pass=%q", p.cfg.Username, p.cfg.Password)
	}

	// 2. Explicit configJSON overrides SecretStore
	overrideJSON, _ := json.Marshal(map[string]interface{}{
		"username": "override-user",
		"password": "override-password",
	})
	if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", overrideJSON); err != nil {
		t.Fatalf("Provision override failed: %v", err)
	}
	if p.cfg.Username != "override-user" || p.cfg.Password != "override-password" {
		t.Fatalf("expected explicit override credentials, got user=%q pass=%q", p.cfg.Username, p.cfg.Password)
	}

	// 3. Missing SecretStore entries fall back cleanly without error
	pEmpty := &blackholeSidecarPlugin{
		secretFetcher: func(_ context.Context, _ string) (string, bool) { return "", false },
	}
	if err := pEmpty.Provision(ctx, "rw.qtopie.cosmos.blackhole", nil); err != nil {
		t.Fatalf("Provision with empty SecretStore failed: %v", err)
	}
	if pEmpty.cfg.Username == "" || pEmpty.cfg.Password == "" {
		t.Fatalf("expected default fallback credentials, got user=%q pass=%q", pEmpty.cfg.Username, pEmpty.cfg.Password)
	}
}

func TestBlackholeSidecarPlugin_LocalConfigFallback(t *testing.T) {
	origExe := executablePath
	t.Cleanup(func() { executablePath = origExe })

	ctx := context.Background()
	noopSecret := func(_ context.Context, _ string) (string, bool) { return "", false }

	t.Run("empty host config loads local config.json and serves public dir", func(t *testing.T) {
		binDir := t.TempDir()
		shareDir := t.TempDir()
		pubDir := filepath.Join(shareDir, "public")
		if err := os.MkdirAll(pubDir, 0755); err != nil {
			t.Fatalf("mkdir public: %v", err)
		}
		if err := os.WriteFile(filepath.Join(pubDir, "hello.txt"), []byte("from-local-cfg"), 0644); err != nil {
			t.Fatalf("write hello.txt: %v", err)
		}
		port := getFreePort(t)
		localCfg, _ := json.Marshal(map[string]any{
			"share_dir":   shareDir,
			"port":        port,
			"enable_smb":  false,
			"enable_nfs":  false,
			"enable_mdns": false,
		})
		if err := os.WriteFile(filepath.Join(binDir, "config.json"), localCfg, 0644); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		executablePath = func() (string, error) {
			return filepath.Join(binDir, "blackhole-plugin"), nil
		}

		p := &blackholeSidecarPlugin{secretFetcher: noopSecret}
		if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", nil); err != nil {
			t.Fatalf("Provision failed: %v", err)
		}
		if p.cfg.ShareDir != shareDir || p.cfg.PublicDir != pubDir {
			t.Fatalf("unexpected dirs: share=%q public=%q, want share=%q public=%q", p.cfg.ShareDir, p.cfg.PublicDir, shareDir, pubDir)
		}
		if err := p.Start(ctx, "rw.qtopie.cosmos.blackhole"); err != nil {
			t.Fatalf("Start failed: %v", err)
		}
		t.Cleanup(func() { _ = p.Stop(ctx, "rw.qtopie.cosmos.blackhole") })

		var resp *http.Response
		var err error
		for i := 0; i < 20; i++ {
			resp, err = http.Get("http://127.0.0.1:" + port + "/public/hello.txt")
			if err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("GET /public/hello.txt failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != "from-local-cfg" {
			t.Fatalf("GET /public/hello.txt = %d %q, want 200 %q", resp.StatusCode, string(body), "from-local-cfg")
		}
	})

	t.Run("host config overrides local config.json", func(t *testing.T) {
		binDir := t.TempDir()
		localShare := t.TempDir()
		hostShare := t.TempDir()
		localCfg, _ := json.Marshal(map[string]any{"share_dir": localShare})
		if err := os.WriteFile(filepath.Join(binDir, "config.json"), localCfg, 0644); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		executablePath = func() (string, error) {
			return filepath.Join(binDir, "blackhole-plugin"), nil
		}

		hostCfg, _ := json.Marshal(map[string]any{"share_dir": hostShare})
		p := &blackholeSidecarPlugin{secretFetcher: noopSecret}
		if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", hostCfg); err != nil {
			t.Fatalf("Provision failed: %v", err)
		}
		if p.cfg.ShareDir != hostShare {
			t.Fatalf("ShareDir = %q, want host override %q", p.cfg.ShareDir, hostShare)
		}
	})

	t.Run("missing local config.json keeps defaults", func(t *testing.T) {
		binDir := t.TempDir()
		executablePath = func() (string, error) {
			return filepath.Join(binDir, "blackhole-plugin"), nil
		}
		t.Setenv("BLACKHOLE_SHARE_DIR", "")

		p := &blackholeSidecarPlugin{secretFetcher: noopSecret}
		if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", nil); err != nil {
			t.Fatalf("Provision failed: %v", err)
		}
		if p.cfg.ShareDir != "./nas_share" {
			t.Fatalf("ShareDir = %q, want default ./nas_share", p.cfg.ShareDir)
		}
	})

	t.Run("invalid local config.json returns error", func(t *testing.T) {
		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(binDir, "config.json"), []byte("{not-json"), 0644); err != nil {
			t.Fatalf("write invalid config.json: %v", err)
		}
		executablePath = func() (string, error) {
			return filepath.Join(binDir, "blackhole-plugin"), nil
		}

		p := &blackholeSidecarPlugin{secretFetcher: noopSecret}
		if err := p.Provision(ctx, "rw.qtopie.cosmos.blackhole", nil); err == nil {
			t.Fatal("expected error for invalid local config.json")
		}
	})
}
