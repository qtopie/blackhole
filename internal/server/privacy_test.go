package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/qtopie/blackhole/internal/config"
)

func TestPrivacySensitivityHeadersAndPreFlight_SPEC_BH_PRIV_001(t *testing.T) {
	tmp := t.TempDir()
	shareDir := filepath.Join(tmp, "share")
	pubDir := filepath.Join(shareDir, "public")
	privDir := filepath.Join(shareDir, "private")
	relexDir := filepath.Join(shareDir, ".relex")
	for _, d := range []string{pubDir, privDir, relexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	_ = os.WriteFile(filepath.Join(relexDir, "secret.jpg"), []byte("secret"), 0o644)

	cfg := &config.Config{
		Port:      "0",
		Username:  "admin",
		Password:  "pass123",
		ShareDir:  shareDir,
		PublicDir: pubDir,
		AlbumDir:  shareDir,
		BooksDir:  filepath.Join(tmp, "books"),
	}
	srv := NewServer(cfg)

	cases := []struct {
		name           string
		method         string
		target         string
		auth           bool
		modelClearance string
		wantSens       string
		wantStatus     int
	}{
		{"public_s0_header", "GET", "/api/nas/endpoints", false, "", "S0", http.StatusOK},
		{"public_s0_allowed_for_s0_model", "GET", "/api/nas/endpoints", false, "S0", "S0", http.StatusOK},
		{"normal_album_s1_header", "GET", "/api/album/photos", true, "S1", "S1", http.StatusOK},
		{"private_dir_s2_denied_for_s1", "GET", "/api/album/photos?dir=private", true, "S1", "S2", http.StatusForbidden},
		{"private_dir_s2_allowed_for_s2", "GET", "/api/album/photos?dir=private", true, "S2", "S2", http.StatusOK},
		{"relex_s3_denied_for_s1", "GET", "/api/album/photos?dir=.relex&show_hidden=1", true, "S1", "S3", http.StatusForbidden},
		{"relex_s3_denied_for_s2", "GET", "/api/album/photos?dir=.relex&show_hidden=1", true, "S2", "S3", http.StatusForbidden},
		{"relex_s3_denied_for_invalid_clearance", "GET", "/api/album/photos?dir=.relex&show_hidden=1", true, "INVALID", "S3", http.StatusForbidden},
		{"relex_s3_allowed_for_s3_local_model", "GET", "/api/album/photos?dir=.relex&show_hidden=1", true, "S3", "S3", http.StatusOK},
		{"relex_s3_browser_without_header_unaffected", "GET", "/api/album/photos?dir=.relex&show_hidden=1", true, "", "S3", http.StatusOK},
		{"webdav_relex_s3_denied_for_s2", "GET", "/shared/.relex/secret.jpg", true, "S2", "S3", http.StatusForbidden},
		{"vault_s3_denied_for_s2", "GET", "/api/vault/download?file=a.enc", true, "S2", "S3", http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			if tc.auth {
				req.SetBasicAuth(cfg.Username, cfg.Password)
			}
			if tc.modelClearance != "" {
				req.Header.Set(HeaderModelClearance, tc.modelClearance)
			}
			w := httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(w, req)

			if gotSens := w.Header().Get(HeaderSensitivity); gotSens != tc.wantSens {
				t.Errorf("%s = %q, want %q", HeaderSensitivity, gotSens, tc.wantSens)
			}
			if w.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d (body=%s)", w.Code, tc.wantStatus, w.Body.String())
			}
		})
	}
}
