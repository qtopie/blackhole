package server

import (
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/qtopie/blackhole/internal/album"
)

const (
	// HeaderSensitivity declares the data sensitivity level (S0..S3) of a Blackhole resource.
	HeaderSensitivity = "X-Cosmos-Sensitivity"
	// HeaderModelClearance carries the calling AI model's clearance (S0..S3) for pre-flight enforcement.
	HeaderModelClearance = "X-Cosmos-Model-Clearance"
)

func sensitivityRank(raw string) int {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return -1
	}
}

func hasPrivateSegment(raw string) bool {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for _, seg := range strings.Split(cleaned, "/") {
		if strings.EqualFold(strings.TrimSpace(seg), "private") {
			return true
		}
	}
	return false
}

// classifyRequestSensitivity classifies a Blackhole HTTP request into S0..S3.
// S3 covers /api/vault/*, show_hidden=1/true, and any dot-prefixed hidden path (e.g. .relex).
// S2 covers paths/params containing a "private" segment.
// S0 covers /public/* and /api/nas/endpoints.
// S1 is the default for all other authenticated/internal endpoints.
func classifyRequestSensitivity(c *gin.Context) string {
	reqPath := path.Clean(c.Request.URL.Path)

	if reqPath == "/api/vault" || strings.HasPrefix(reqPath, "/api/vault/") {
		return "S3"
	}

	showHidden := strings.ToLower(strings.TrimSpace(c.Query("show_hidden")))
	if showHidden == "1" || showHidden == "true" {
		return "S3"
	}

	candidates := []string{
		reqPath,
		c.Query("dir"),
		c.Query("path"),
		c.Query("file"),
		c.Query("target"),
	}

	for _, cand := range candidates {
		if strings.TrimSpace(cand) == "" {
			continue
		}
		if album.IsHiddenPath(cand) {
			return "S3"
		}
	}

	for _, cand := range candidates {
		if hasPrivateSegment(cand) {
			return "S2"
		}
	}

	if reqPath == "/public" || strings.HasPrefix(reqPath, "/public/") || reqPath == "/api/nas/endpoints" {
		return "S0"
	}

	return "S1"
}

func privacyClearanceMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		required := classifyRequestSensitivity(c)
		c.Header(HeaderSensitivity, required)

		rawClearance := strings.TrimSpace(c.GetHeader(HeaderModelClearance))
		if rawClearance == "" {
			c.Next()
			return
		}

		clrRank := sensitivityRank(rawClearance)
		reqRank := sensitivityRank(required)
		if clrRank < reqRank {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error":                "privacy clearance denied",
				"required_sensitivity": required,
				"model_clearance":      rawClearance,
			})
			return
		}

		c.Next()
	}
}
