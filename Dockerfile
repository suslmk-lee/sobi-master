# 모바일 API 서버(cmd/server). 프론트엔드 빌드는 필요 없다.
FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o server ./cmd/server

FROM alpine:latest
RUN apk --no-cache add ca-certificates tzdata

# 앱이 "오늘"을 서버의 지역 시간으로 정하므로 한국 시간이어야 한다.
ENV TZ=Asia/Seoul

WORKDIR /app
COPY --from=builder /app/server /app/wails.json ./

EXPOSE 8080
USER nobody
CMD ["./server"]
