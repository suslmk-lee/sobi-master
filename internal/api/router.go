package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// maxBody 는 요청 본문 크기 제한.
const maxBody = 1 << 20

// Config 는 라우터 설정.
type Config struct {
	// Receiver 의 공개 메서드를 RPC 로 연다(보통 *app.App).
	Receiver any
	// APIKey 는 /api/* 의 Bearer 키. 비어 있으면 AllowNoAuth 가 아닌 한 모두 401.
	APIKey      string
	AllowNoAuth bool // 로컬 개발 전용
	CORSOrigins []string
	Version     string
}

// NewRouter 는 /health 와 /api/* 를 연다.
func NewRouter(cfg Config) *gin.Engine {
	reg := newRegistry(cfg.Receiver, DesktopOnly)

	r := gin.New()
	r.Use(gin.Logger(), gin.CustomRecovery(func(c *gin.Context, _ any) {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal"})
	}))

	// CORS 는 인증보다 먼저 — 사전 요청(OPTIONS)에는 Authorization 이 없다.
	cc := cors.DefaultConfig()
	if len(cfg.CORSOrigins) > 0 {
		cc.AllowOrigins = cfg.CORSOrigins
	} else {
		cc.AllowAllOrigins = true
	}
	cc.AllowMethods = []string{"GET", "POST", "OPTIONS"}
	cc.AllowHeaders = []string{"Origin", "Content-Length", "Content-Type", "Authorization"}
	r.Use(cors.New(cc))
	// 등록되지 않은 /api 경로도 키 없이는 401 이 되도록 전역에 건다.
	r.Use(auth(cfg.APIKey, cfg.AllowNoAuth))
	r.Use(gzip.Gzip(gzip.DefaultCompression))

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "version": cfg.Version})
	})
	r.GET("/api/methods", func(c *gin.Context) {
		c.JSON(http.StatusOK, reg.list())
	})
	r.POST("/api/rpc/:method", func(c *gin.Context) { serveRPC(c, reg) })
	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	})
	return r
}

func serveRPC(c *gin.Context, reg *registry) {
	name := c.Param("method")
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	res, err := reg.call(name, body)
	switch {
	case errors.Is(err, errUnknownMethod):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case err != nil:
		log.Printf("rpc %s: %v", name, err)
		c.JSON(http.StatusBadRequest, gin.H{"error": publicError(err)})
	default:
		c.JSON(http.StatusOK, res)
	}
}

func auth(key string, allowNoAuth bool) gin.HandlerFunc {
	// 길이까지 감춰 상수 시간으로 비교하려고 해시끼리 비교한다.
	want := sha256.Sum256([]byte(key))
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if p != "/api" && !strings.HasPrefix(p, "/api/") {
			return
		}
		if key == "" && allowNoAuth {
			return
		}
		scheme, token, _ := strings.Cut(strings.TrimSpace(c.GetHeader("Authorization")), " ")
		got := sha256.Sum256([]byte(strings.TrimSpace(token)))
		if key == "" || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		}
	}
}

// publicError 는 앱에 돌려줄 오류 문구. DB 접속 오류에는 접속 사용자·호스트·DB 이름이 들어 있어
// 그대로 내보내지 않고 짧은 안내로 바꾼다(자세한 내용은 서버 로그에 남는다).
func publicError(err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	for _, s := range []string{"failed to connect", "dial tcp", "connection refused", "password authentication", "sslmode", "postgres://", "postgresql://"} {
		if strings.Contains(low, s) {
			return "서버가 데이터베이스에 연결하지 못했습니다. 잠시 후 다시 시도해 주세요"
		}
	}
	return msg
}
