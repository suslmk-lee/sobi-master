// 모바일 앱용 클라우드(Fly.io) API 서버. 데스크톱 앱과 같은 DB 를 쓴다.
//
// 환경 변수: DATABASE_URL(필수), API_KEY(필수, 로컬 개발은 ALLOW_NO_AUTH=1 로 생략),
// PORT(기본 8080), CORS_ORIGINS(쉼표로 구분, 비우면 모두 허용).
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // TZ=Asia/Seoul 이 시간대 자료 없는 환경에서도 먹도록

	"github.com/gin-gonic/gin"

	"sobi/internal/api"
	"sobi/internal/app"
	"sobi/internal/version"
)

// shutdownTimeout 은 종료 신호 뒤 처리 중인 요청을 기다리는 시간.
const shutdownTimeout = 10 * time.Second

func main() {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		log.Fatal("DATABASE_URL 이 필요합니다")
	}
	key := strings.TrimSpace(os.Getenv("API_KEY"))
	noAuth := os.Getenv("ALLOW_NO_AUTH") == "1"
	if key == "" {
		if !noAuth {
			log.Fatal("API_KEY 가 필요합니다 (로컬 개발만 ALLOW_NO_AUTH=1)")
		}
		log.Print("경고: API_KEY 없이 시작합니다 — /api 가 누구에게나 열려 있습니다")
	}

	// 앱 버전은 데스크톱과 같이 wails.json 을 따른다(작업 디렉토리에 두고 읽는다).
	raw, err := os.ReadFile("wails.json")
	if err != nil {
		log.Printf("wails.json 을 읽지 못함: %v", err)
	}
	app.Version = version.Parse(raw)

	a := app.NewWithDSN(dsn)
	// 백업과 자동 등록은 데스크톱 앱의 몫이라 켜지 않는다. 백업은 서버의 임시 디스크에 남아 봐야
	// 쓸모가 없고, 자동 등록 루프를 양쪽에서 돌리면 같은 DB 에 동시에 쓰게 된다(게다가 서버는
	// 요청이 없으면 꺼져서 주기 실행을 믿을 수 없다).
	app.Start(a, context.Background(), app.Options{Backup: false, AutoPost: false})
	defer app.Stop(a)

	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	var origins []string
	for _, o := range strings.Split(os.Getenv("CORS_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, o)
		}
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{
		Addr: "0.0.0.0:" + port,
		Handler: api.NewRouter(api.Config{
			Receiver: a, APIKey: key, AllowNoAuth: noAuth, CORSOrigins: origins, Version: app.Version,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			log.Printf("종료: %v", err)
		}
	}()

	log.Printf("API 서버 v%s 시작: :%s", app.Version, port)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Printf("서버 시작 실패: %v", err)
		app.Stop(a)
		os.Exit(1)
	}
	<-done
}
