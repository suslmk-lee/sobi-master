#!/usr/bin/env bash
# 새 버전 배포 준비: 버전 올리기 → DMG 빌드 → Windows zip 빌드 → 변경 사항 초안.
#
#   scripts/release.sh 1.1.0            # 유니버설 DMG
#   scripts/release.sh 1.1.0 arm64      # Apple Silicon 전용 DMG
#
# 하는 일
#   0. Go 테스트를 돌린다(DB 테스트 포함 — 아래 "테스트" 참고). 실패하면 아무것도 바꾸지 않고 멈춘다
#   1. wails.json 의 info.productVersion 을 새 버전으로 바꾼다 (앱 화면에 보이는 버전)
#   2. scripts/build-dmg.sh 로 DMG 를 만든다
#   3. scripts/build-windows.sh 로 Windows zip(sobi-<버전>-windows-amd64.zip)을 만든다 (맥에서 크로스 컴파일)
#   4. 지난 태그 이후 커밋 제목으로 변경 사항 초안을 만든다 (feat → 새 기능, fix → 고친 점, perf → 빨라진 점)
#
# 하지 않는 일 (끝에 안내한다)
#   커밋·태그·푸시와 GitHub 릴리스 만들기. 공개 저장소에 올리는 일이라 직접 확인하고 한다.
#   앱은 GitHub Releases 의 v<버전> 릴리스를 보고 '새 버전 받기'를 띄우고, 릴리스 설명을 '바뀌는 점'으로,
#   첨부한 DMG(맥)·zip(Windows)을 내려받을 파일로 쓴다.
set -euo pipefail

VERSION="${1:-}"
ARCH="${2:-universal}"
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "사용법: $0 <버전 예: 1.1.0> [universal|arm64|amd64]" >&2
	exit 1
fi
TAG="v$VERSION"

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
	echo "$TAG 태그가 이미 있습니다" >&2
	exit 1
fi

# 테스트가 실패하면 아무것도 바꾸지 않고 멈춘다. DB 테스트는 TEST_DATABASE_URL 이 있으면 그 DB 로,
# 없으면 켜져 있는 Docker 에 잠깐 띄운 빈 Postgres 로 돌린다(Docker Desktop 을 대신 켜지는 않는다).
echo "▶ 테스트"
[ -f frontend/dist/index.html ] || { mkdir -p frontend/dist && echo '<!doctype html>' > frontend/dist/index.html; } # go:embed 용 자리
if [ -n "${TEST_DATABASE_URL:-}" ]; then
	go test -count=1 -p 1 ./...
else
	DOCKER="$(command -v docker || true)"
	[ -z "$DOCKER" ] && [ -x /Applications/Docker.app/Contents/Resources/bin/docker ] && DOCKER=/Applications/Docker.app/Contents/Resources/bin/docker
	if [ -n "$DOCKER" ] && "$DOCKER" info >/dev/null 2>&1; then
		PGNAME="sobi-release-test-$$"
		"$DOCKER" run -d --rm --name "$PGNAME" -e POSTGRES_PASSWORD=sobitest -p 127.0.0.1::5432 postgres:16-alpine >/dev/null
		trap '"$DOCKER" stop "$PGNAME" >/dev/null 2>&1 || true' EXIT
		for _ in $(seq 60); do "$DOCKER" exec "$PGNAME" pg_isready -U postgres >/dev/null 2>&1 && break; sleep 1; done
		PGPORT="$("$DOCKER" port "$PGNAME" 5432/tcp | head -1 | sed 's/.*://')"
		TEST_DATABASE_URL="postgres://postgres:sobitest@127.0.0.1:$PGPORT/postgres?sslmode=disable" go test -count=1 -p 1 ./...
		"$DOCKER" stop "$PGNAME" >/dev/null 2>&1 || true
		trap - EXIT
	elif [ "${SKIP_DB_TESTS:-}" = 1 ]; then
		echo "⚠ DB 테스트를 건너뜁니다(SKIP_DB_TESTS=1) — DB 없이 도는 테스트만 돌립니다" >&2
		go test -count=1 ./...
	else
		echo "DB 테스트를 돌릴 곳이 없습니다: TEST_DATABASE_URL 을 주거나 Docker Desktop 을 켜세요 (건너뛰려면 SKIP_DB_TESTS=1)" >&2
		exit 1
	fi
fi

echo "▶ 버전 $VERSION (wails.json)"
node -e '
const fs = require("fs");
const j = JSON.parse(fs.readFileSync("wails.json", "utf8"));
j.info = j.info || {};
j.info.productVersion = process.argv[1];
fs.writeFileSync("wails.json", JSON.stringify(j, null, 2) + "\n");
' "$VERSION"

scripts/build-dmg.sh "$ARCH"
DMG="build/bin/sobi-${VERSION}-macOS-${ARCH}.dmg"

scripts/build-windows.sh amd64 "$VERSION"
WINZIP="build/bin/sobi-${VERSION}-windows-amd64.zip"

echo "▶ 변경 사항 초안"
PREV="$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || true)"
RANGE="HEAD"
[ -n "$PREV" ] && RANGE="$PREV..HEAD"
NOTES="build/bin/release-notes-$TAG.md"
section() { # $1=제목 $2=커밋 접두어
	local lines
	lines="$(git log --no-merges --pretty=format:%s "$RANGE" | sed -nE "s/^$2(\([^)]*\))?!?: *(.+)$/- \2/p")"
	if [ -n "$lines" ]; then
		printf '## %s\n%s\n\n' "$1" "$lines"
	fi
}
{
	section "새 기능" "feat"
	section "고친 점" "fix"
	section "빨라진 점" "perf"
} >"$NOTES"
[ -s "$NOTES" ] || echo "- (변경 사항을 적어 주세요)" >"$NOTES"

cat <<EOF

✔ 준비 끝: $DMG
          $WINZIP
  변경 사항 초안: $NOTES  (${PREV:-처음}부터 지금까지의 커밋 — 다듬어서 쓰세요)

남은 일
  1) 버전 변경을 커밋하고 태그를 올립니다
       git commit -am "release: $TAG" && git tag $TAG && git push origin HEAD $TAG
  2) GitHub 에서 릴리스를 만듭니다
       https://github.com/suslmk-lee/sobi-master/releases/new?tag=$TAG
       - 제목: $TAG
       - 설명: 위 초안을 붙여 넣고 다듬기 (앱의 '바뀌는 점'에 그대로 보입니다)
       - 파일: $DMG 와 $WINZIP 두 개를 끌어다 첨부
     '릴리스 게시'를 누르면, 이전 버전 앱에서 '새 버전 받기'가 나타납니다.
EOF
