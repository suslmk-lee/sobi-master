// Package app 은 소비마스터의 업무 로직(프론트엔드가 부르는 API)을 담는다.
// 데스크톱(Wails)과 모바일 API 서버가 같은 App 을 쓴다.
//
// 규칙: *App 의 공개(대문자) 메서드 = 프론트엔드 API. 데스크톱은 이 App 을 임베딩해
// 그대로 바인딩하고, 모바일 서버는 같은 메서드를 HTTP 로 연다. 그래서 API 가 아닌
// 수명 주기·도우미는 메서드가 아니라 패키지 함수(Start/Stop/CSV)로 둔다.
package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sobi/internal/classifier"
	"sobi/internal/store"
)

// App 은 프론트엔드에서 호출하는 모든 API 메서드가 붙는 곳.
type App struct {
	ctx context.Context
	mu  sync.Mutex
	st  *store.Store
	cl  *classifier.Classifier
	// open 은 DB 에 접속한다. 데스크톱은 config.json, 서버는 환경 변수의 연결 문자열을 쓴다.
	open func() (*store.Store, error)
	// lastDeleted 는 일괄/단건 삭제 직후 복원(Undo)을 위한 백업.
	lastDeleted []store.Transaction
	// lastDeletedLinks 는 삭제된 거래 중 선불권 충전이었던 것의 연결(원래 거래 ID 기준).
	// 삭제 취소는 새 ID 로 거래를 다시 만들기 때문에, 이 표로 새 거래에 연결을 되살린다.
	lastDeletedLinks map[int64]store.PrepaidLink
	// lastDeletedDues 는 삭제된 거래 중 회비 납부로 넣었거나 회비 아님으로 뺐던 것의 연결.
	lastDeletedDues map[int64]store.DuesLink
	// backupMu 는 로컬 백업을 한 번에 하나만 수행하도록 직렬화한다.
	backupMu   sync.Mutex
	backupDone chan struct{}
	// autoPostDone 은 정기결제 자동 등록 루프를 멈추는 신호.
	autoPostDone chan struct{}
	// warmDone 은 연결 살려 두기 루프를 멈추는 신호.
	warmDone chan struct{}
}

// Version 은 외부 요청(User-Agent)에 싣는 앱 버전. 실행 파일이 시작할 때 채운다.
var Version = "dev"

// backupInterval 는 앱 실행 중 자동 로컬 백업 주기.
const backupInterval = 6 * time.Hour

// backupKeep 는 보관할 백업 파일 개수(오래된 것부터 삭제).
const backupKeep = 7

// New 는 설정 파일(config.json)의 연결 문자열로 접속하는 App (데스크톱).
func New() *App {
	return &App{ctx: context.Background(), open: store.Open}
}

// NewWithDSN 은 주어진 Postgres 연결 문자열로 접속하는 App (모바일 API 서버).
func NewWithDSN(dsn string) *App {
	return &App{ctx: context.Background(), open: func() (*store.Store, error) { return store.OpenURL(dsn) }}
}

// Options 는 Start 때 켤 배경 작업.
type Options struct {
	// Backup 은 로컬 SQLite 스냅샷 백업(시작 직후·주기·종료 시). 데스크톱 전용.
	Backup bool
	// AutoPost 는 정기결제 자동 등록·바구니·환율 따라잡기 루프.
	AutoPost bool
}

// Start 는 DB 에 접속하고 배경 작업을 시작한다. 접속에 실패해도 멈추지 않는다 —
// 화면에 오류가 표시되고 다음 API 호출에서 자동으로 다시 시도한다.
func Start(a *App, ctx context.Context, opt Options) {
	if ctx != nil {
		a.ctx = ctx
	}
	log.Printf("앱 시작")
	if err := a.ensure(); err != nil {
		log.Printf("시작 시 DB 연결 실패: %v", err)
	}
	a.startWarmLoop()
	if opt.Backup {
		a.startBackupLoop()
	}
	if opt.AutoPost {
		a.startAutoPostLoop()
	}
}

// warmEvery 는 연결을 확인하는 간격. 쉬는 연결이 풀에서 정리(poolMaxIdleTime)되거나 중간에서
// 끊기기 전에 확인해, 화면을 다시 열 때 새 연결(수백 ms)을 기다리지 않게 한다.
const warmEvery = 3 * time.Minute

// startWarmLoop 은 warmEvery 마다 연결 store.WarmConns 개를 확인하고, 끊긴 것은 다시 맺어 둔다.
// 시작 직후의 연결은 store 가 접속하면서 미리 맺는다.
func (a *App) startWarmLoop() {
	a.warmDone = make(chan struct{})
	done := a.warmDone
	go func() {
		t := time.NewTicker(warmEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				// 새로 접속하지는 않는다(접속은 화면 호출이 한다). 종료 중에 닫힌 연결을 쓰지 않게 잠금 안에서 꺼낸다.
				a.mu.Lock()
				st := a.st
				a.mu.Unlock()
				if st != nil {
					st.Warm(a.ctx, store.WarmConns)
				}
			case <-done:
				return
			}
		}
	}()
}

// startBackupLoop 은 시작 직후 한 번, 이후 backupInterval 마다 로컬 백업을 수행한다.
func (a *App) startBackupLoop() {
	a.backupDone = make(chan struct{})
	go func() {
		// 시작 직후 UI 를 막지 않도록 잠깐 뒤에 첫 백업
		select {
		case <-time.After(5 * time.Second):
		case <-a.backupDone:
			return
		}
		if _, err := a.doBackup(); err != nil {
			logIf("자동 백업(시작)", err)
		}
		t := time.NewTicker(backupInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if _, err := a.doBackup(); err != nil {
					logIf("자동 백업(주기)", err)
				}
			case <-a.backupDone:
				return
			}
		}
	}()
}

// ensure 는 DB 연결을 보장한다. 시작 시 실패했어도 호출 시마다 다시 시도하므로
// 네트워크가 복구되거나 설정을 고치면 앱 재시작 없이도 동작한다.
func (a *App) ensure() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st != nil {
		return nil
	}
	open := a.open
	if open == nil {
		open = store.Open
	}
	st, err := open()
	if err != nil {
		return err
	}
	a.st = st
	a.cl = classifier.New(st)
	return nil
}

// Stop 은 배경 작업을 멈추고 연결을 닫는다. 백업을 켰으면 종료 전 마지막 스냅샷을 남긴다.
func Stop(a *App) {
	if a.warmDone != nil {
		close(a.warmDone)
	}
	if a.autoPostDone != nil {
		close(a.autoPostDone)
	}
	// 백업 루프를 멈추고, 종료 전 마지막 스냅샷을 남긴다.
	if a.backupDone != nil {
		close(a.backupDone)
		if _, err := a.doBackup(); err != nil {
			logIf("자동 백업(종료)", err)
		}
	}
	// backupMu 를 잡아 진행 중 백업이 끝난 뒤 연결을 닫는다(백업 중 Close 방지).
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	// 자동 등록도 마찬가지 — 한 달치를 쓰는 도중에 연결이 닫히지 않게 끝나길 기다린다.
	autoPostMu.Lock()
	defer autoPostMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st != nil {
		a.st.Close()
		a.st = nil
	}
}

// LogIf 는 err 가 있으면 로그에 남긴다 (데스크톱 전용 코드에서도 같은 형식을 쓰도록).
func LogIf(op string, err error) { logIf(op, err) }

func logIf(op string, err error) {
	if err != nil {
		log.Printf("%s: %v", op, err)
	}
}

// ---- 로컬 백업 ----

// BackupInfo 는 로컬 백업 한 건의 요약(경로/시각/크기/테이블별 행 수).
type BackupInfo struct {
	Path   string         `json:"path"`
	Time   string         `json:"time"` // 파일 수정 시각 "2006-01-02 15:04:05"
	SizeKB int64          `json:"sizeKB"`
	Counts map[string]int `json:"counts"`
}

func backupInfoOf(path string, counts map[string]int) BackupInfo {
	info := BackupInfo{Path: path, Counts: counts}
	if fi, err := os.Stat(path); err == nil {
		info.Time = fi.ModTime().Format("2006-01-02 15:04:05")
		info.SizeKB = fi.Size() / 1024
	}
	return info
}

// doBackup 은 현재 연결된 DB 를 로컬 SQLite 로 스냅샷 백업한다(직렬화, 재연결하지 않음).
// 연결이 없으면 건너뛴다. 종료/주기/수동 백업이 공유한다.
func (a *App) doBackup() (BackupInfo, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mu.Lock()
	st := a.st
	a.mu.Unlock()
	if st == nil {
		return BackupInfo{}, fmt.Errorf("DB 미연결 — 백업을 건너뜁니다")
	}
	dir, err := store.BackupDir()
	if err != nil {
		return BackupInfo{}, err
	}
	p := filepath.Join(dir, "sobi_"+time.Now().Format("20060102_150405")+".db")
	counts, err := st.BackupToSQLite(p)
	if err != nil {
		return BackupInfo{}, err
	}
	a.pruneBackups(dir, backupKeep)
	log.Printf("로컬 백업 완료: %s (%v)", p, counts)
	return backupInfoOf(p, counts), nil
}

// pruneBackups 는 백업 파일이 keep 개를 넘으면 오래된 것부터 지운다.
// 파일명이 타임스탬프라 사전순 정렬 = 시간순.
func (a *App) pruneBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := []string{}
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "sobi_") && strings.HasSuffix(n, ".db") {
			names = append(names, n)
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	for _, n := range names[:len(names)-keep] {
		_ = os.Remove(filepath.Join(dir, n))
	}
}

// BackupNow 는 사용자가 즉시 백업을 요청할 때 호출된다(필요 시 연결부터 시도).
func (a *App) BackupNow() (BackupInfo, error) {
	if err := a.ensure(); err != nil {
		return BackupInfo{}, err
	}
	return a.doBackup()
}

// GetLastBackup 은 가장 최근 백업 파일의 정보를 돌려준다(없으면 Path 빈 값).
func (a *App) GetLastBackup() (BackupInfo, error) {
	dir, err := store.BackupDir()
	if err != nil {
		return BackupInfo{}, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return BackupInfo{}, err
	}
	latest := ""
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "sobi_") && strings.HasSuffix(n, ".db") && n > latest {
			latest = n
		}
	}
	if latest == "" {
		return BackupInfo{}, nil
	}
	return backupInfoOf(filepath.Join(dir, latest), nil), nil
}

// ---- 귀속자 / 카테고리 / 결제수단 ----

func (a *App) ListMembers() ([]store.Member, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.ListMembers()
}

func (a *App) AddMember(name string) (store.Member, error) {
	if err := a.ensure(); err != nil {
		return store.Member{}, err
	}
	m, err := a.st.AddMember(name)
	logIf("AddMember", err)
	return m, err
}

func (a *App) DeleteMember(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteMember(id)
}

func (a *App) ListCategories() ([]store.Category, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.ListCategories()
}

// AddCategory 는 카테고리를 추가한다. parentID>0 이면 그 주 카테고리의 부로 만든다
// (부의 수입/지출/이체 종류는 주를 따른다).
func (a *App) AddCategory(name, kind string, parentID int64) (store.Category, error) {
	if err := a.ensure(); err != nil {
		return store.Category{}, err
	}
	c, err := a.st.AddCategory(name, kind, parentID)
	logIf("AddCategory", err)
	return c, err
}

// MoveCategoryTo 는 카테고리를 같은 그룹(같은 종류의 주끼리 / 같은 주 아래 부끼리)
// 안에서 toIndex 자리로 옮긴다(0부터). 드래그로 순서를 바꿀 때 쓴다.
// 여기서 정한 순서가 거래 등록·필터의 카테고리 드롭다운에도 그대로 반영된다.
func (a *App) MoveCategoryTo(id int64, toIndex int) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.MoveCategoryTo(id, toIndex)
	logIf("MoveCategoryTo", err)
	return err
}

// MoveCategory 는 같은 그룹 안에서 한 칸 옮긴다. delta 는 -1(위) 또는 +1(아래).
// 드래그가 어려운 경우를 위해 키보드(↑/↓)에서 쓴다.
func (a *App) MoveCategory(id int64, delta int) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.MoveCategory(id, delta)
	logIf("MoveCategory", err)
	return err
}

// SetCategoryFixed 는 카테고리의 고정비 표시를 켜거나 끈다(구성원 분석의 생활 소비에서 뺀다).
func (a *App) SetCategoryFixed(id int64, fixed bool) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetCategoryFixed(id, fixed)
	logIf("SetCategoryFixed", err)
	return err
}

// SetCategorySpendClass 는 카테고리의 지출 성격을 정한다: "" 미지정(부는 주를 따름) | essential | discretionary | waste.
// 낭비율(GetSpendingHealth)이 이 값으로 거래를 나눈다.
func (a *App) SetCategorySpendClass(id int64, v string) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetCategorySpendClass(id, v)
	logIf("SetCategorySpendClass", err)
	return err
}

// GetSpendingHealth 는 그달의 낭비율과 구성, 최근 6개월 추이, 낭비 상위 목록. 계산은 DB 의 dash 뷰에 있어
// 개인 대시보드가 읽는 숫자와 같다. GetDashboard 응답 모양은 모바일도 쓰므로 거기에 합치지 않는다.
func (a *App) GetSpendingHealth(year, month int) (store.SpendingHealth, error) {
	if err := a.ensure(); err != nil {
		return store.SpendingHealth{}, err
	}
	h, err := a.st.SpendingHealth(year, month)
	logIf("GetSpendingHealth", err)
	return h, err
}

// SetCategoryDefaultMember 는 카테고리 기본 귀속자를 정한다(0 이면 비움).
func (a *App) SetCategoryDefaultMember(id, memberID int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetCategoryDefaultMember(id, memberID)
	logIf("SetCategoryDefaultMember", err)
	return err
}

// SetCategoryParent 는 카테고리의 상위(주)를 바꾼다. parentID=0 이면 주로 승격.
func (a *App) SetCategoryParent(id, parentID int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetCategoryParent(id, parentID)
	logIf("SetCategoryParent", err)
	return err
}

// RenameCategory 는 카테고리 이름을 바꾼다(설정 > 카테고리의 수정 팝업).
func (a *App) RenameCategory(id int64, name string) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.RenameCategory(id, name)
	logIf("RenameCategory", err)
	return err
}

func (a *App) DeleteCategory(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteCategory(id)
}

func (a *App) ListPaymentMethods() ([]store.PaymentMethod, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.ListPaymentMethods()
}

func (a *App) AddPaymentMethod(name, typ string) (store.PaymentMethod, error) {
	if err := a.ensure(); err != nil {
		return store.PaymentMethod{}, err
	}
	p, err := a.st.AddPaymentMethod(name, typ)
	logIf("AddPaymentMethod", err)
	return p, err
}

func (a *App) DeletePaymentMethod(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeletePaymentMethod(id)
}

// ---- 거래 ----

func (a *App) ListTransactions(filter store.TxFilter) ([]store.Transaction, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	txs, err := a.st.ListTransactions(filter)
	if err == nil {
		a.annotateDues(txs)
		a.annotateTransit(txs)
		a.annotateBaskets(txs)
	}
	return txs, err
}

// GetMerchantSuggestions 는 수동 등록 내용 칸 자동완성용: query 를 포함하는 과거 가맹점과
// 그 가맹점의 최근 거래 정보(메모/귀속자/카테고리/결제수단/구분)를 최근순으로 돌려준다.
func (a *App) GetMerchantSuggestions(query string) ([]store.MerchantSuggestion, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(query) == "" {
		return []store.MerchantSuggestion{}, nil
	}
	return a.st.MerchantSuggestions(query, 8)
}

// AddTransaction 은 수동 등록. 학습된 규칙(가맹점+금액)이 있으면 규칙이 우선하여
// 폼 기본값(기본 귀속자 등)을 덮어쓰고 자동 분류한다. 이미 있는 규칙이므로 다시
// 학습하지 않아 규칙이 오염되지 않는다. 규칙이 없을 때는 폼 값 그대로 저장하고,
// 사용자가 카테고리까지 골라 직접 분류한 경우에만 그 분류를 규칙으로 학습한다.
// (귀속자는 기본값이 채워질 수 있어 단독으로는 학습 신호로 보지 않는다.)
func (a *App) AddTransaction(t store.Transaction) (int64, error) {
	if err := a.ensure(); err != nil {
		return 0, err
	}
	if t.Date == "" || t.Amount <= 0 {
		return 0, fmt.Errorf("날짜와 금액(양수)은 필수입니다")
	}
	if err := store.ValidateInstallment(t); err != nil {
		return 0, err
	}
	t.Source = "manual"

	rule, err := a.cl.Match(t.Merchant, t.Amount)
	if err != nil {
		logIf("AddTransaction(분류)", err)
		return 0, err
	}
	matched := rule != nil
	if matched {
		// 규칙 우선: 폼 기본값을 무시하고 규칙의 분류로 덮어쓴다.
		if rule.MemberID != nil {
			id := *rule.MemberID
			t.MemberID = &id
		}
		if rule.CategoryID != nil {
			id := *rule.CategoryID
			t.CategoryID = &id
		}
		t.AutoClassified = true
	}

	id, err := a.st.AddTransaction(t)
	if err != nil {
		logIf("AddTransaction", err)
		return 0, err
	}
	if !matched && t.CategoryID != nil {
		a.learn(t)
	}
	return id, nil
}

// ClassifyTransaction 은 사용자가 거래의 분류(귀속자/카테고리/결제수단)를 확정할 때
// 호출된다. 거래를 갱신하고 핑거프린트 규칙을 학습해 다음 달부터 자동 분류한다.
func (a *App) ClassifyTransaction(t store.Transaction) error {
	if err := a.ensure(); err != nil {
		return err
	}
	if err := store.ValidateInstallment(t); err != nil {
		return err
	}
	t.AutoClassified = false
	if err := a.st.UpdateTransaction(t); err != nil {
		logIf("ClassifyTransaction", err)
		return err
	}
	a.learn(t)
	return nil
}

func (a *App) UpdateTransaction(t store.Transaction) error {
	if err := a.ensure(); err != nil {
		return err
	}
	if err := store.ValidateInstallment(t); err != nil {
		return err
	}
	err := a.st.UpdateTransaction(t)
	logIf("UpdateTransaction", err)
	return err
}

func (a *App) DeleteTransaction(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	if t, err := a.st.GetTransaction(id); err == nil {
		links, lerr := a.st.PrepaidLinksFor([]int64{id})
		logIf("DeleteTransaction(선불권 연결 백업)", lerr)
		dues, derr := a.st.DuesLinksFor([]int64{id})
		logIf("DeleteTransaction(회비 연결 백업)", derr)
		a.mu.Lock()
		a.lastDeleted = []store.Transaction{t}
		a.lastDeletedLinks = links
		a.lastDeletedDues = dues
		a.mu.Unlock()
	}
	return a.st.DeleteTransaction(id)
}

// BatchDelete 는 여러 거래를 한 번에 삭제하고 복원용 백업을 남긴다.
func (a *App) BatchDelete(ids []int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	backup, err := a.st.GetTransactions(ids)
	if err != nil {
		return err
	}
	links, err := a.st.PrepaidLinksFor(ids)
	if err != nil {
		return err
	}
	dues, err := a.st.DuesLinksFor(ids)
	if err != nil {
		return err
	}
	if err := a.st.DeleteTransactions(ids); err != nil {
		return err
	}
	a.mu.Lock()
	a.lastDeletedLinks = links
	a.lastDeletedDues = dues
	a.lastDeleted = backup
	a.mu.Unlock()
	return nil
}

// UndoDelete 는 마지막 삭제(단건/일괄)를 되돌린다. 새 ID로 다시 추가된다.
func (a *App) UndoDelete() (int, error) {
	if err := a.ensure(); err != nil {
		return 0, err
	}
	a.mu.Lock()
	backup := a.lastDeleted
	links := a.lastDeletedLinks
	dues := a.lastDeletedDues
	a.lastDeleted = nil
	a.lastDeletedLinks = nil
	a.lastDeletedDues = nil
	a.mu.Unlock()
	n := 0
	for _, t := range backup {
		oldID := t.ID
		t.ID = 0
		newID, err := a.st.AddTransaction(t)
		if err != nil {
			return n, err
		}
		if l, ok := links[oldID]; ok {
			logIf("UndoDelete(선불권 연결 복원)", a.st.RestorePrepaidLink(newID, l))
		}
		if l, ok := dues[oldID]; ok {
			logIf("UndoDelete(회비 연결 복원)", a.st.RestoreDuesLink(newID, l))
		}
		n++
	}
	return n, nil
}

// CanUndo 는 되돌릴 삭제가 있는지 본다.
func (a *App) CanUndo() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.lastDeleted) > 0
}

// BatchClassify 는 여러 거래의 귀속자/카테고리를 한 번에 지정한다(0은 변경 안 함).
// learn 이 true 일 때만 분류 규칙을 학습한다(대량 처리 시 규칙 오염 방지를 위해 기본 false).
func (a *App) BatchClassify(ids []int64, memberID, categoryID int64, learn bool) error {
	if err := a.ensure(); err != nil {
		return err
	}
	// 대상 거래를 쿼리 1회로 읽고, 예전처럼 ids 순서대로 처리한다
	// (학습 순서가 규칙 갱신 결과에 영향을 주므로 순서를 유지한다).
	found, err := a.st.GetTransactions(ids)
	if err != nil {
		return err
	}
	byID := make(map[int64]store.Transaction, len(found))
	for _, t := range found {
		byID[t.ID] = t
	}

	// 학습을 할 때만 규칙·이름을 한 번씩 읽어 루프 내내 재사용한다.
	var ls *classifier.LearnSession
	var nc *nameCache
	if learn {
		if ls, err = a.cl.NewLearnSession(); err != nil {
			return err
		}
		nc = newNameCache(a.st)
	}

	for _, id := range ids {
		t, ok := byID[id]
		if !ok {
			continue // 없는 ID 는 건너뛴다
		}
		if memberID > 0 {
			m := memberID
			t.MemberID = &m
		}
		if categoryID > 0 {
			c := categoryID
			t.CategoryID = &c
		}
		t.AutoClassified = false
		if err := a.st.UpdateTransaction(t); err != nil {
			return err
		}
		if learn {
			logIf("규칙 학습", ls.Learn(nc.fill(t)))
		}
	}
	return nil
}

// BatchSetExcludePerf 는 선택한 거래들을 카드 실적 계산에서 제외/포함으로 한 번에 바꾼다.
// 세금·공과금처럼 카드사가 실적에 넣어주지 않는 결제를 가져온 뒤 일괄로 표시할 때 쓴다.
func (a *App) BatchSetExcludePerf(ids []int64, exclude bool) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetExcludePerf(ids, exclude)
	logIf("BatchSetExcludePerf", err)
	return err
}

// ---- 카드 혜택 자료 ----

// GetCardBenefits 는 카드 한 장의 혜택 목록.
func (a *App) GetCardBenefits(pmID int64) ([]store.CardBenefit, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.ListCardBenefits(pmID)
}

// GetAllCardBenefits 는 전체 카드의 혜택을 카드ID → 목록으로 돌려준다.
func (a *App) GetAllCardBenefits() (map[int64][]store.CardBenefit, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.AllCardBenefits()
}

// SaveCardBenefit 은 혜택 한 줄을 추가(ID=0)하거나 수정한다.
func (a *App) SaveCardBenefit(b store.CardBenefit) (store.CardBenefit, error) {
	if err := a.ensure(); err != nil {
		return store.CardBenefit{}, err
	}
	if strings.TrimSpace(b.Area) == "" {
		return store.CardBenefit{}, fmt.Errorf("혜택 영역은 필수입니다")
	}
	saved, err := a.st.SaveCardBenefit(b)
	logIf("SaveCardBenefit", err)
	return saved, err
}

func (a *App) DeleteCardBenefit(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteCardBenefit(id)
}

// MoveCardBenefit 은 혜택 표시 순서를 위(-1)/아래(+1)로 옮긴다.
func (a *App) MoveCardBenefit(id int64, delta int) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.MoveCardBenefit(id, delta)
	logIf("MoveCardBenefit", err)
	return err
}

// ---- 캐시백 ----

// GetCashback 은 해당 월의 카드별 캐시백 집계와, 오늘 기준 아직 추가 캐시백을
// 받을 수 있는(기한이 남은) 결제 목록을 함께 돌려준다.
func (a *App) GetCashback(year, month int) (store.CashbackReport, error) {
	if err := a.ensure(); err != nil {
		return store.CashbackReport{}, err
	}
	return a.st.Cashback(year, month, time.Now())
}

// MarkPaid 는 선택한 결제들의 카드대금 납부일을 기록한다.
// paidAt 이 비어 있으면 오늘로 기록하고, "-" 면 기록을 지운다.
func (a *App) MarkPaid(ids []int64, paidAt string) error {
	if err := a.ensure(); err != nil {
		return err
	}
	switch paidAt {
	case "":
		paidAt = time.Now().Format("2006-01-02")
	case "-":
		paidAt = ""
	}
	err := a.st.SetPaidAt(ids, paidAt)
	logIf("MarkPaid", err)
	return err
}

// ApplyRulesToUnclassified 는 학습된 규칙을 미분류 거래에 소급 적용한다.
// month 가 빈 문자열이면 전체. 적용된 건수를 돌려준다.
func (a *App) ApplyRulesToUnclassified(month string) (int, error) {
	if err := a.ensure(); err != nil {
		return 0, err
	}
	txs, err := a.st.ListTransactions(store.TxFilter{Month: month, UnclassifiedOnly: true})
	if err != nil {
		return 0, err
	}
	// 규칙은 이 루프에서 바뀌지 않으므로 한 번만 읽어 재사용한다.
	matcher, err := a.cl.Matcher()
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, t := range txs {
		rule := matcher.Match(t.Merchant, t.Amount)
		if rule == nil {
			continue
		}
		t.AutoClassified = false
		classifier.Apply(&t, rule) // 빈 필드만 채움
		if t.AutoClassified {
			if err := a.st.UpdateTransaction(t); err != nil {
				return applied, err
			}
			applied++
		}
	}
	return applied, nil
}

// nameCache 는 규칙 라벨에 쓸 귀속자/카테고리 이름을 처음 필요할 때 한 번만 읽어 둔다.
// 여러 건을 학습하는 루프에서 목록 조회가 건마다 반복되지 않게 한다.
// 조회에 실패하면 이름을 비워 둔다(라벨만 비어 학습 자체는 계속된다).
type nameCache struct {
	st      *store.Store
	members map[int64]string
	cats    map[int64]string
}

func newNameCache(st *store.Store) *nameCache { return &nameCache{st: st} }

// fill 은 거래에 비어 있는 귀속자/카테고리 이름을 채워 돌려준다.
func (n *nameCache) fill(t store.Transaction) store.Transaction {
	if t.MemberID != nil && t.MemberName == "" {
		if n.members == nil {
			n.members = map[int64]string{}
			if ms, err := n.st.ListMembers(); err == nil {
				for _, m := range ms {
					n.members[m.ID] = m.Name
				}
			}
		}
		t.MemberName = n.members[*t.MemberID]
	}
	if t.CategoryID != nil && t.CategoryName == "" {
		if n.cats == nil {
			n.cats = map[int64]string{}
			if cs, err := n.st.ListCategories(); err == nil {
				for _, c := range cs {
					n.cats[c.ID] = c.Name
				}
			}
		}
		t.CategoryName = n.cats[*t.CategoryID]
	}
	return t
}

// learn 은 규칙 라벨에 쓸 이름을 채운 뒤 분류 규칙을 학습한다(단건). 실패해도 거래 저장은 유지.
func (a *App) learn(t store.Transaction) {
	logIf("규칙 학습", a.cl.Learn(newNameCache(a.st).fill(t)))
}

// ---- 카드 ----

// SaveCard 는 카드 등록/수정. ID 가 0이면 새 카드.
func (a *App) SaveCard(p store.PaymentMethod) (store.PaymentMethod, error) {
	if err := a.ensure(); err != nil {
		return p, err
	}
	if p.Name == "" {
		return p, fmt.Errorf("카드 이름은 필수입니다")
	}
	p.Type = "card"
	saved, err := a.st.SavePaymentMethod(p)
	logIf("SaveCard", err)
	return saved, err
}

// GetCardStatuses 는 모든 카드의 현재 실적기간 사용액/한도 달성 현황.
func (a *App) GetCardStatuses() ([]store.CardStatus, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CardStatuses(time.Now())
}

// GetCardBreakdown 은 카드 한 장의 기간 내 가맹점별/카테고리별 지출 분석.
func (a *App) GetCardBreakdown(pmID int64, start, end string) (store.CardBreakdown, error) {
	if err := a.ensure(); err != nil {
		return store.CardBreakdown{}, err
	}
	return a.st.CardBreakdown(pmID, start, end)
}

// GetCardBillTransactions 는 카드 청구서 한 장(이용기간 start~end)에 들어가는 거래.
// 할부 건은 이 기간에 걸친 회차와 그 금액(installmentSeq·billAmount)이 채워진다.
func (a *App) GetCardBillTransactions(pmID int64, start, end string) ([]store.Transaction, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CardBillTransactions(pmID, start, end)
}

// ---- 규칙 / 집계 ----

func (a *App) ListRules() ([]store.Rule, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.ListRules()
}

func (a *App) DeleteRule(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteRule(id)
}

func (a *App) GetMonthlySummary(year, month int) (store.MonthlySummary, error) {
	if err := a.ensure(); err != nil {
		return store.MonthlySummary{}, err
	}
	return a.st.MonthlySummary(year, month)
}

// GetMonthlyTrend 는 (year, month) 까지 최근 n개월의 수입/지출/이체 추이.
func (a *App) GetMonthlyTrend(year, month, n int) ([]store.MonthPoint, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.MonthlyTrend(year, month, n)
}

// GetDailyExpenses 는 해당 월의 일별 지출 합계.
func (a *App) GetDailyExpenses(year, month int) ([]store.DayPoint, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.DailyExpenses(year, month)
}

// GetTopMerchants 는 해당 월 지출 상위 가맹점.
func (a *App) GetTopMerchants(year, month, limit int) ([]store.NamedAmount, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.TopMerchants(year, month, limit)
}

// ---- 통계 ----

// GetDailyByDimension 은 해당 월의 일별 지출을 차원(paymentMethod|member|category)별로 분해한다.
func (a *App) GetDailyByDimension(year, month int, dimension string) (store.DailyByDimension, error) {
	if err := a.ensure(); err != nil {
		return store.DailyByDimension{}, err
	}
	return a.st.DailyByDimension(year, month, dimension)
}

// GetCardPaces 는 실적 목표가 설정된 카드의 현재 실적기간 누적 진행 현황.
func (a *App) GetCardPaces() ([]store.CardPace, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CardPaces(time.Now())
}

// GetCardCategoryBreakdown 은 해당 월의 결제수단별 카테고리 지출 구성.
func (a *App) GetCardCategoryBreakdown(year, month int) ([]store.CardCategory, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CardCategoryBreakdown(year, month)
}

// GetMemberCategoryBreakdown 은 해당 월의 귀속자별 카테고리 지출 구성.
func (a *App) GetMemberCategoryBreakdown(year, month int) ([]store.CardCategory, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.MemberCategoryBreakdown(year, month)
}

// GetMemberTrend 는 귀속자별 최근 n개월 지출 추이.
func (a *App) GetMemberTrend(year, month, n int) (store.CategoryTrend, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryTrend{}, err
	}
	return a.st.MemberTrend(year, month, n)
}

// GetMemberStats 는 귀속자별 지출 요약(총액·비중·전월 대비·최다 카테고리/가맹점).
func (a *App) GetMemberStats(year, month int) ([]store.MemberStat, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.MemberStats(year, month)
}

// GetCategoryMemberBreakdown 은 해당 월의 카테고리별 귀속자 지출 구성. level 은 main|sub.
func (a *App) GetCategoryMemberBreakdown(year, month int, level string) ([]store.CardCategory, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CategoryMemberBreakdown(year, month, level)
}

// GetCategoryMatrix 는 카테고리×월 히트맵용: 전체 카테고리의 최근 n개월 월별 지출. level 은 main|sub.
func (a *App) GetCategoryMatrix(year, month, n int, level string) (store.CategoryTrend, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryTrend{}, err
	}
	return a.st.CategoryMatrix(year, month, n, level)
}

// GetCategoryDetail 은 카테고리 한 개의 상세 분석. period 는 month|prev|recent30.
func (a *App) GetCategoryDetail(year, month int, categoryID int64, period string) (store.CategoryDetail, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryDetail{}, err
	}
	return a.st.CategoryDetail(year, month, categoryID, period, time.Now(), 12)
}

// GetCategoryMonthly 는 카테고리 한 개를 "월 × 항목"으로 쪼갠 표.
// by 는 sub|merchant|member|payment. n 은 개월 수(1~24).
func (a *App) GetCategoryMonthly(year, month, n int, categoryID int64, by string) (store.CategoryTrend, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryTrend{}, err
	}
	if n < 1 || n > 24 {
		n = 6
	}
	return a.st.CategoryMonthly(year, month, n, categoryID, by)
}

// GetMemberAnalysis 는 구성원 한 사람의 기간(period: month|prev|recent30) 분석.
func (a *App) GetMemberAnalysis(year, month int, memberID int64, period string) (store.MemberAnalysis, error) {
	if err := a.ensure(); err != nil {
		return store.MemberAnalysis{}, err
	}
	return a.st.MemberAnalysis(year, month, memberID, period, time.Now())
}

// GetMemberHabit 은 한 사람이 한 카테고리(회사점심 등)에 반복해서 쓰는 모습.
// placeSpan 은 '자주 간 곳'을 셀 기간: period(분석 기간) | 3m | 1y.
func (a *App) GetMemberHabit(year, month int, memberID, categoryID int64, period, placeSpan string) (store.MemberHabit, error) {
	if err := a.ensure(); err != nil {
		return store.MemberHabit{}, err
	}
	return a.st.MemberHabit(year, month, memberID, categoryID, period, placeSpan, time.Now())
}

// GetMemberMonthly 는 한 사람의 월 × 항목 표. by 는 category|merchant|payment.
func (a *App) GetMemberMonthly(year, month, n int, memberID int64, by string) (store.CategoryTrend, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryTrend{}, err
	}
	if n < 1 || n > 24 {
		n = 6
	}
	return a.st.MemberMonthly(year, month, n, memberID, by)
}

// GetMemberTx 는 구성원 분석의 막대·칸 하나의 거래 목록. by 는 category|merchant|payment|kind|all.
func (a *App) GetMemberTx(memberID int64, from, to, by, key string, categoryID int64) ([]store.Transaction, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.MemberTx(memberID, from, to, by, key, categoryID)
}

// GetCategoryDetailTx 는 카테고리 상세 막대 한 줄의 거래 목록. 기간은 GetCategoryDetail 과 같은
// period(month|prev|recent30) 기준, by 는 sub|merchant|member|payment, key 는 막대에 찍힌 이름 그대로.
func (a *App) GetCategoryDetailTx(year, month int, categoryID int64, period, by, key string) ([]store.Transaction, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CategoryDetailTx(year, month, categoryID, period, time.Now(), by, key)
}

// GetCategoryMonthlyTx 는 월 × 항목 표의 칸 하나에 들어 있는 거래 목록.
// ym 은 "YYYY-MM", key 는 표에 찍힌 항목 이름 그대로.
func (a *App) GetCategoryMonthlyTx(ym string, categoryID int64, by, key string) ([]store.Transaction, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.CategoryMonthlyTx(ym, categoryID, by, key)
}

// GetMatrixCellTx 는 카테고리 × 월 히트맵의 칸 하나에 들어 있는 거래 목록.
// name 은 표에 찍힌 카테고리 이름 그대로, level 은 main|sub.
func (a *App) GetMatrixCellTx(ym, name, level string) ([]store.Transaction, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.MatrixCellTx(ym, name, level)
}

// GetCategoryCompare 는 카테고리별 이번 달 vs 전월 지출 비교(증감액 큰 순). level 은 main|sub.
func (a *App) GetCategoryCompare(year, month int, level string) (store.CategoryCompare, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryCompare{}, err
	}
	return a.st.CategoryCompare(year, month, level)
}

// GetYearSummary 는 연간 보기(12개월 추이 + 전년 대비 + 카테고리).
func (a *App) GetYearSummary(year int) (store.YearSummary, error) {
	if err := a.ensure(); err != nil {
		return store.YearSummary{}, err
	}
	return a.st.YearSummary(year)
}

// ---- 예산 ----

// ListBudgets 는 ym("*"=매월 기본, "YYYY-MM"=해당 월 전용)으로 설정된 예산 목록.
func (a *App) ListBudgets(ym string) ([]store.Budget, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.ListBudgets(ym)
}

// SetBudget 은 (카테고리, ym) 예산을 저장한다. amount<=0 이면 해제.
func (a *App) SetBudget(categoryID int64, ym string, amount int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetBudget(categoryID, ym, amount)
	logIf("SetBudget", err)
	return err
}

func (a *App) DeleteBudget(categoryID int64, ym string) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteBudget(categoryID, ym)
}

// GetBudgetStatuses 는 해당 월의 예산 대비 지출 현황.
func (a *App) GetBudgetStatuses(year, month int) ([]store.BudgetStatus, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.BudgetStatuses(year, month)
}

// ---- 대시보드 통합 ----

// DashboardData 는 대시보드 한 화면에 필요한 모든 집계를 한 번에 담는다.
type DashboardData struct {
	Summary        store.MonthlySummary  `json:"summary"`
	Prev           store.MonthlySummary  `json:"prev"`
	Trend          []store.MonthPoint    `json:"trend"`
	Daily          []store.DayPoint      `json:"daily"`
	Top            []store.NamedAmount   `json:"top"`
	Cards          []store.CardStatus    `json:"cards"`
	PaymentMethods []store.PaymentMethod `json:"paymentMethods"`
	Budgets        []store.BudgetStatus  `json:"budgets"`
}

// GetDashboard 는 대시보드용 집계를 한 호출로 모아 돌려준다(라운드트립 감소).
func (a *App) GetDashboard(year, month int) (DashboardData, error) {
	if err := a.ensure(); err != nil {
		return DashboardData{}, err
	}
	py, pm := year, month-1
	if pm == 0 {
		py, pm = year-1, 12
	}
	// 서로 상관없는 조회 8개 — 동시에 돌린다 (각자 d 의 다른 칸에만 쓴다)
	var d DashboardData
	now := time.Now()
	err := parallel(
		func() (err error) { d.Summary, err = a.st.MonthlySummary(year, month); return },
		func() (err error) { d.Prev, err = a.st.MonthlySummary(py, pm); return },
		func() (err error) { d.Trend, err = a.st.MonthlyTrend(year, month, 6); return },
		func() (err error) { d.Daily, err = a.st.DailyExpenses(year, month); return },
		func() (err error) { d.Top, err = a.st.TopMerchants(year, month, 10); return },
		func() (err error) { d.Cards, err = a.st.CardStatuses(now); return },
		func() (err error) { d.PaymentMethods, err = a.st.ListPaymentMethods(); return },
		func() (err error) { d.Budgets, err = a.st.BudgetStatuses(year, month); return },
	)
	return d, err
}

// ---- 규칙 수동 편집 ----

// SaveRule 은 규칙을 추가/수정한다. ID 가 0이면 새 규칙.
func (a *App) SaveRule(r store.Rule) error {
	if err := a.ensure(); err != nil {
		return err
	}
	if strings.TrimSpace(r.Merchant) == "" {
		return fmt.Errorf("가맹점명은 필수입니다")
	}
	if r.AmountMin < 0 || r.AmountMax < r.AmountMin {
		return fmt.Errorf("금액 구간이 올바르지 않습니다")
	}
	if r.MemberID == nil && r.CategoryID == nil {
		return fmt.Errorf("귀속자나 카테고리 중 하나는 지정해야 합니다")
	}
	if r.ID == 0 {
		_, err := a.st.AddRule(r)
		logIf("SaveRule(추가)", err)
		return err
	}
	err := a.st.UpdateRule(r)
	logIf("SaveRule(수정)", err)
	return err
}

// ---- 고정비(정기결제) ----

// RecurringItem 은 정기 거래(반복 결제) 한 건의 해당 월 발생 현황.
type RecurringItem struct {
	Label      string `json:"label"`
	Merchant   string `json:"merchant"`
	AmountMin  int64  `json:"amountMin"`
	AmountMax  int64  `json:"amountMax"`
	Months     int    `json:"months"`     // 최근 구간에서 등장한 서로 다른 월 수(정기성 근거)
	Seen       bool   `json:"seen"`       // 해당 월에 이미 발생했는지
	SeenAmount int64  `json:"seenAmount"` // 발생한 금액
	SeenDate   string `json:"seenDate"`
}

// recurringMinMonths 는 정기로 인정할 최소 등장 월 수.
const recurringMinMonths = 2

// GetRecurringStatus 는 학습된 규칙 중 최근 6개월간 2개월 이상 등장한(=실제 반복되는)
// 거래만 골라, 해당 월에 이미 발생했는지 본다. 아직 안 빠진 항목을 위로 정렬한다.
func (a *App) GetRecurringStatus(year, month int) ([]RecurringItem, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	rules, err := a.st.ListRules()
	if err != nil {
		return nil, err
	}
	// 해당 월을 마지막으로 하는 최근 6개월 거래
	end := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0).AddDate(0, 0, -1)
	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -5, 0)
	target := fmt.Sprintf("%04d-%02d", year, month)
	txs, err := a.st.ListTransactions(store.TxFilter{
		From: start.Format("2006-01-02"),
		To:   end.Format("2006-01-02"),
	})
	if err != nil {
		return nil, err
	}

	// 규칙 × 거래를 전부 대조하므로 가맹점명 정규화를 미리 한 번씩만 해 둔다
	// (예전에는 대조 한 쌍마다 양쪽을 다시 정규화했다).
	normTx := make([]string, len(txs))
	for i, t := range txs {
		normTx[i] = classifier.Normalize(t.Merchant)
	}

	unseen := []RecurringItem{}
	seen := []RecurringItem{}
	for _, r := range rules {
		months := map[string]bool{}
		normRule := classifier.Normalize(r.Merchant)
		it := RecurringItem{Label: r.Label, Merchant: r.Merchant, AmountMin: r.AmountMin, AmountMax: r.AmountMax}
		for i, t := range txs {
			if !classifier.RuleMatchesNorm(r, normRule, normTx[i], t.Amount) {
				continue
			}
			if len(t.Date) >= 7 {
				months[t.Date[:7]] = true
			}
			if len(t.Date) >= 7 && t.Date[:7] == target {
				it.Seen = true
				it.SeenAmount = t.Amount
				it.SeenDate = t.Date
			}
		}
		it.Months = len(months)
		if it.Months < recurringMinMonths {
			continue // 일회성 규칙은 정기결제로 보지 않는다
		}
		if it.Seen {
			seen = append(seen, it)
		} else {
			unseen = append(unseen, it)
		}
	}
	return append(unseen, seen...), nil
}

// ---- CSV 내보내기 ----

// CSV 는 필터에 맞는 거래를 CSV(UTF-8 BOM, 엑셀 호환)로 만든다. 파일로 저장하는 건
// 각 플랫폼의 몫이다(데스크톱: 저장 대화상자, 모바일 서버: 내려받기 응답).
func CSV(a *App, filter store.TxFilter) (data []byte, count int, err error) {
	if err := a.ensure(); err != nil {
		return nil, 0, err
	}
	txs, err := a.st.ListTransactions(filter)
	if err != nil {
		return nil, 0, err
	}

	dir := map[string]string{"income": "수입", "expense": "지출", "transfer": "이체"}
	var b strings.Builder
	b.WriteString("\uFEFF") // 엑셀에서 한글 깨짐 방지용 BOM
	b.WriteString("날짜,구분,금액,가맹점,메모,귀속자,카테고리,결제수단\n")
	for _, t := range txs {
		fields := []string{
			t.Date, dir[t.Direction], strconv.FormatInt(t.Amount, 10),
			t.Merchant, t.Memo, t.MemberName, t.CategoryName, t.PaymentMethodName,
		}
		for i, f := range fields {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(csvField(f))
		}
		b.WriteByte('\n')
	}
	return []byte(b.String()), len(txs), nil
}

// csvField 는 콤마/따옴표/줄바꿈이 있으면 따옴표로 감싸고 내부 따옴표를 이스케이프한다.
func csvField(s string) string {
	if strings.ContainsAny(s, ",\"\n") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

// won 은 천 단위 콤마 + "원" (백엔드 알림 문구용).
func won(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(s[i])
	}
	r := b.String()
	if neg {
		r = "-" + r
	}
	return r + "원"
}

// GetCumulativeCompare 는 해당 월과 전월의 일별 누적 지출 비교.
func (a *App) GetCumulativeCompare(year, month int) (store.CumCompare, error) {
	if err := a.ensure(); err != nil {
		return store.CumCompare{}, err
	}
	return a.st.CumulativeCompare(year, month, time.Now())
}

// GetWeekdayAverages 는 해당 월의 요일별 평균 지출.
func (a *App) GetWeekdayAverages(year, month int) ([]store.WeekdayAvg, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.WeekdayAverages(year, month)
}

// GetCategoryTrend 는 (year, month) 까지 최근 n개월의 카테고리별 지출 추이. level 은 main|sub.
func (a *App) GetCategoryTrend(year, month, n int, level string) (store.CategoryTrend, error) {
	if err := a.ensure(); err != nil {
		return store.CategoryTrend{}, err
	}
	return a.st.CategoryTrend(year, month, n, level)
}

// SetPaymentMethodClosed 는 결제수단(카드 등)을 해지 처리한다. closedAt 은 해지일(YYYY-MM-DD),
// 빈 값이면 해지를 취소하고 다시 사용 중으로 돌린다. 거래 기록은 그대로 연결돼 남는다.
func (a *App) SetPaymentMethodClosed(id int64, closedAt string) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.SetPaymentMethodClosed(id, closedAt)
	logIf("결제수단 해지 설정", err)
	return err
}
