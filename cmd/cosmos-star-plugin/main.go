package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/qtopie/blackhole/internal/config"
	"github.com/qtopie/blackhole/internal/netbios"
	"github.com/qtopie/blackhole/internal/nfs"
	"github.com/qtopie/blackhole/internal/server"
	"github.com/qtopie/blackhole/internal/smb"
	"github.com/qtopie/blackhole/internal/zeroconf"
	"github.com/qtopie/cosmos-plugin-sdk/pluginsdk"
)

type sidecarConfig struct {
	ShareDir      string `json:"share_dir,omitempty"`
	PublicDir     string `json:"public_dir,omitempty"`
	AlbumDir      string `json:"album_dir,omitempty"`
	BooksDir      string `json:"books_dir,omitempty"`
	Port          string `json:"port,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	EnableSMB     *bool  `json:"enable_smb,omitempty"`
	SMBPort       string `json:"smb_port,omitempty"`
	EnableNFS     *bool  `json:"enable_nfs,omitempty"`
	NFSPort       string `json:"nfs_port,omitempty"`
	NFSAllowedIPs string `json:"nfs_allowed_ips,omitempty"`
	EnableMDNS    *bool  `json:"enable_mdns,omitempty"`
}

type blackholeSidecarPlugin struct {
	mu            sync.Mutex
	cfg           *config.Config
	enableMDNS    bool
	started       bool
	httpSrv       *server.Server
	smbSrv        *smb.Server
	nbSrv         *netbios.Server
	nfsSrv        *nfs.Server
	zc            *zeroconf.Service
	secretFetcher func(ctx context.Context, key string) (string, bool)
}

func defaultFetchDaprSecret(ctx context.Context, daprHost, daprPort, key string) (string, bool) {
	host := strings.TrimSpace(daprHost)
	if host == "" {
		host = "127.0.0.1"
	}
	port := strings.TrimSpace(daprPort)
	if port == "" {
		port = "3500"
	}
	reqURL := fmt.Sprintf("http://%s:%s/v1.0/secrets/cosmos-secrets/%s", host, port, url.PathEscape(key))
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var payload map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", false
	}
	if v := strings.TrimSpace(payload[key]); v != "" {
		return v, true
	}
	return "", false
}

func (p *blackholeSidecarPlugin) fetchSecret(ctx context.Context, cfg *config.Config, keys ...string) (string, bool) {
	fn := p.secretFetcher
	if fn == nil {
		fn = func(c context.Context, k string) (string, bool) {
			return defaultFetchDaprSecret(c, cfg.DaprHost, cfg.DaprPort, k)
		}
	}
	for _, k := range keys {
		if v, ok := fn(ctx, k); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

func (p *blackholeSidecarPlugin) Capabilities() []string {
	return []string{pluginsdk.CapabilityLifecycle}
}

func (p *blackholeSidecarPlugin) ModuleIDs() []string {
	return []string{"rw.qtopie.cosmos.blackhole"}
}

func (p *blackholeSidecarPlugin) Name() string {
	return "Blackhole NAS"
}

func (p *blackholeSidecarPlugin) Version() string {
	return "1.0.0"
}

var executablePath = os.Executable

func loadLocalSidecarConfig() (json.RawMessage, error) {
	exe, err := executablePath()
	if err != nil {
		return nil, fmt.Errorf("resolve executable path: %w", err)
	}
	cfgPath := filepath.Join(filepath.Dir(exe), "config.json")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read local sidecar config %q: %w", cfgPath, err)
	}
	return json.RawMessage(data), nil
}

func (p *blackholeSidecarPlugin) Provision(ctx context.Context, _ string, configJSON json.RawMessage) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	cfg := config.LoadConfig()
	enableMDNS := true
	var explicitUser, explicitPass bool

	trimmed := strings.TrimSpace(string(configJSON))
	cfgSource := "host"
	if trimmed == "" || trimmed == "null" {
		localData, err := loadLocalSidecarConfig()
		if err != nil {
			return err
		}
		if len(localData) > 0 {
			configJSON = localData
			trimmed = strings.TrimSpace(string(configJSON))
			cfgSource = "local_file"
		} else {
			cfgSource = "defaults"
		}
	}
	slog.InfoContext(ctx, "[Blackhole-Sidecar] loading configuration", "source", cfgSource)

	if trimmed != "" && trimmed != "null" {
		var sc sidecarConfig
		if err := json.Unmarshal(configJSON, &sc); err != nil {
			return fmt.Errorf("invalid blackhole sidecar config: %w", err)
		}
		if sc.ShareDir != "" {
			cfg.ShareDir = sc.ShareDir
			if sc.PublicDir == "" {
				cfg.PublicDir = filepath.Join(sc.ShareDir, "public")
			}
			if sc.AlbumDir == "" {
				cfg.AlbumDir = filepath.Join(sc.ShareDir, "photos")
			}
			if sc.BooksDir == "" {
				cfg.BooksDir = filepath.Join(sc.ShareDir, "books")
			}
		}
		if sc.PublicDir != "" {
			cfg.PublicDir = sc.PublicDir
		}
		if sc.AlbumDir != "" {
			cfg.AlbumDir = sc.AlbumDir
		}
		if sc.BooksDir != "" {
			cfg.BooksDir = sc.BooksDir
		}
		if sc.Port != "" {
			cfg.Port = sc.Port
		}
		if sc.Username != "" {
			cfg.Username = sc.Username
			explicitUser = true
		}
		if sc.Password != "" {
			cfg.Password = sc.Password
			explicitPass = true
		}
		if sc.EnableSMB != nil {
			cfg.EnableSMB = *sc.EnableSMB
		}
		if sc.SMBPort != "" {
			cfg.SMBPort = sc.SMBPort
		}
		if sc.EnableNFS != nil {
			cfg.EnableNFS = *sc.EnableNFS
		}
		if sc.NFSPort != "" {
			cfg.NFSPort = sc.NFSPort
		}
		if sc.NFSAllowedIPs != "" {
			cfg.NFSAllowedIPs = sc.NFSAllowedIPs
		}
		if sc.EnableMDNS != nil {
			enableMDNS = *sc.EnableMDNS
		}
	}

	if !explicitUser {
		if u, ok := p.fetchSecret(ctx, cfg, "c:blackhole_user", "blackhole_user"); ok {
			cfg.Username = u
		}
	}
	if !explicitPass {
		if pw, ok := p.fetchSecret(ctx, cfg, "c:blackhole_password", "blackhole_password"); ok {
			cfg.Password = pw
		}
	}

	p.cfg = cfg
	p.enableMDNS = enableMDNS
	return nil
}

func (p *blackholeSidecarPlugin) Start(_ context.Context, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cfg == nil {
		p.cfg = config.LoadConfig()
		p.enableMDNS = true
	}
	if p.started {
		return nil
	}

	if err := os.MkdirAll(p.cfg.ShareDir, 0755); err != nil {
		return fmt.Errorf("create share dir %q: %w", p.cfg.ShareDir, err)
	}

	httpSrv := server.NewServer(p.cfg)
	go func() {
		if err := httpSrv.Start(); err != nil {
			slog.Warn("[Blackhole-Sidecar] HTTP/WebDAV stopped", "err", err)
		}
	}()
	p.httpSrv = httpSrv

	if p.cfg.EnableSMB {
		smbSrv := smb.NewServer(p.cfg)
		go func() {
			if err := smbSrv.Start(); err != nil {
				slog.Warn("[Blackhole-Sidecar] SMB error", "err", err)
			}
		}()
		p.smbSrv = smbSrv

		nbSrv := netbios.NewServer(p.cfg)
		go func() {
			if err := nbSrv.Start(); err != nil {
				slog.Warn("[Blackhole-Sidecar] NetBIOS warning", "err", err)
			}
		}()
		p.nbSrv = nbSrv
	}

	if p.cfg.EnableNFS {
		nfsSrv := nfs.NewServer(p.cfg)
		go func() {
			if err := nfsSrv.Start(); err != nil {
				slog.Warn("[Blackhole-Sidecar] NFSv4 error", "err", err)
			}
		}()
		p.nfsSrv = nfsSrv
	}

	if p.enableMDNS {
		zc, err := zeroconf.RegisterServices(p.cfg)
		if err != nil {
			slog.Warn("[Blackhole-Sidecar] mDNS registration warning", "err", err)
		} else {
			p.zc = zc
		}
	}

	p.started = true
	return nil
}

func (p *blackholeSidecarPlugin) Stop(ctx context.Context, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.started {
		return nil
	}

	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if p.zc != nil {
		p.zc.Shutdown()
		p.zc = nil
	}
	if p.nbSrv != nil {
		_ = p.nbSrv.Shutdown(stopCtx)
		p.nbSrv = nil
	}
	if p.smbSrv != nil {
		_ = p.smbSrv.Shutdown(stopCtx)
		p.smbSrv = nil
	}
	if p.nfsSrv != nil {
		_ = p.nfsSrv.Shutdown(stopCtx)
		p.nfsSrv = nil
	}
	if p.httpSrv != nil {
		_ = p.httpSrv.Shutdown(stopCtx)
		p.httpSrv = nil
	}
	p.started = false
	return nil
}

func (p *blackholeSidecarPlugin) Dispatch(_ context.Context, _ string, operation string, _ json.RawMessage) (json.RawMessage, error) {
	p.mu.Lock()
	cfg := p.cfg
	started := p.started
	p.mu.Unlock()

	if cfg == nil {
		cfg = config.LoadConfig()
	}

	switch operation {
	case "ping":
		return json.Marshal(map[string]interface{}{
			"status":  "ok",
			"plugin":  "rw.qtopie.cosmos.blackhole",
			"version": p.Version(),
		})
	case "status", "health":
		return json.Marshal(map[string]interface{}{
			"status":     "ok",
			"started":    started,
			"share_dir":  cfg.ShareDir,
			"http_port":  cfg.Port,
			"enable_smb": cfg.EnableSMB,
			"enable_nfs": cfg.EnableNFS,
		})
	case "get_nas_endpoints":
		return json.Marshal(map[string]interface{}{
			"webdav": map[string]interface{}{
				"enabled": true,
				"port":    cfg.Port,
			},
			"smb": map[string]interface{}{
				"enabled": cfg.EnableSMB,
				"port":    cfg.SMBPort,
			},
			"nfs": map[string]interface{}{
				"enabled": cfg.EnableNFS,
				"port":    cfg.NFSPort,
			},
		})
	default:
		return nil, fmt.Errorf("unknown operation: %s", operation)
	}
}

func main() {
	pluginsdk.Serve(&blackholeSidecarPlugin{})
}
