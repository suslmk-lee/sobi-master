package app

import (
	"fmt"
	"log"
	"sync"
	"time"

	"sobi/internal/holiday"
	"sobi/internal/store"
)

// ---- 정기결제 자동 등록 ----
//
// 자동 등록을 켠 정기결제는 결제일에 거래가 저절로 생긴다. 결제일이 주말·공휴일이면
// 실제 카드·계좌 결제처럼 다음 업무일로 밀린다.
//
// 지켜야 할 것:
//   - 같은 달은 정확히 한 번. (정기결제, 월) 기록을 DB 가 기본키로 막는다.
//   - 이미 손으로 입력한 결제가 있으면 새로 만들지 않고 그 거래에 연결만 한다.
//   - 자동 등록을 켠 달(AutoSince) 이전으로는 소급하지 않는다.
//   - 결제일이 아직 안 온 달은 만들지 않는다(미래 거래를 미리 만들지 않음).
//
// 데스크톱 앱이라 서버 스케줄러가 없다. 시작 직후와 실행 중 한 시간마다 "밀린 달"을
// 따라잡는 방식이라, 며칠 앱을 안 켰어도 다음에 켜면 빠진 달이 채워진다.

// autoPostInterval 은 앱이 켜져 있는 동안 자동 등록을 다시 확인하는 주기.
// 자정을 넘겨 켜 둔 경우에도 그날 결제일 거래가 생기게 한다.
const autoPostInterval = time.Hour

// autoPostMaxMonths 는 한 번에 따라잡는 최대 개월 수(폭주 방지). 이번 달에서 이만큼 앞 달까지만 본다.
const autoPostMaxMonths = 60

// autoPostMu 는 주기 실행과 수동 실행이 겹치지 않게 한다.
// (겹쳐도 DB 제약 때문에 중복은 안 생기지만, 결과 집계가 엇갈리지 않게 직렬화한다)
var autoPostMu sync.Mutex

// AutoPostItem 은 자동 등록 한 건의 결과.
type AutoPostItem struct {
	SubscriptionID int64  `json:"subscriptionId"`
	Name           string `json:"name"`
	YM             string `json:"ym"`
	PlannedDate    string `json:"plannedDate"` // 원래 결제일
	Date           string `json:"date"`        // 실제 등록 날짜(업무일로 민 뒤)
	Reason         string `json:"reason"`      // 밀린 까닭("토요일", "추석" …). 안 밀렸으면 ""
	Amount         int64  `json:"amount"`
	Matched        bool   `json:"matched"` // 새로 만들지 않고 이미 있던 거래에 연결함
}

// AutoPostResult 는 자동 등록 한 번 돌린 결과.
type AutoPostResult struct {
	Created  int            `json:"created"`
	Matched  int            `json:"matched"`
	Items    []AutoPostItem `json:"items"`
	Warnings []string       `json:"warnings"`
}

// chargeDate 는 정기결제의 ym 달 결제일. planned 는 원래 날짜(말일보다 큰 결제일은 말일로
// 당김), actual 은 주말·공휴일이면 다음 업무일로 민 날짜. 밀다 보면 다음 달로 넘어갈 수 있다.
//
// 날짜 규칙(결제일/N번째 요일)과 휴일 처리(다음·이전 영업일·그대로)는 store.Subscription.ChargeDate
// 가 정한다. 이전 영업일로 당기면 전달로 넘어갈 수 있다.
func chargeDate(sub store.Subscription, ym string, cal *holiday.Calendar) (planned, actual time.Time, err error) {
	return sub.ChargeDate(ym, cal)
}

// chargeWindow 는 ym 달 결제를 실제 거래에서 찾는 날짜 범위(양끝 포함).
// 기본은 그 달 1일~말일이고, 결제일이 다음 달로 밀렸거나 전달로 당겨졌으면 그 날까지 넓힌다.
// 다음 달 결제가 당겨져 이 달 말로 들어와 있으면, 그 거래를 이 달 결제로 가져가지 않도록
// 그 앞날까지만 본다(같은 거래가 두 달에 잡히는 것을 막는다).
func chargeWindow(sub store.Subscription, ym string, cal *holiday.Calendar) (from, to time.Time, err error) {
	first, err := time.Parse("2006-01", ym)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	from, to = first, first.AddDate(0, 1, -1)
	_, actual, err := sub.ChargeDate(ym, cal)
	if err != nil {
		return from, to, nil
	}
	if actual.Before(from) {
		from = actual
	}
	if actual.After(to) {
		to = actual
	}
	if nym := nextYM(ym); sub.DueIn(nym) {
		if _, na, err := sub.ChargeDate(nym, cal); err == nil &&
			na.After(actual) && na.Before(first.AddDate(0, 1, 0)) {
			to = na.AddDate(0, 0, -1)
		}
	}
	// 반대로 전달 결제가 다음 영업일로 밀려 이 달 초에 들어와 있으면 그날까지는 전달 몫이다
	// (10/31 토요일 결제 → 11/2 출금: 11월 범위는 11/3 부터).
	if pym := prevYM(ym); sub.DueIn(pym) {
		if _, pa, err := sub.ChargeDate(pym, cal); err == nil &&
			!pa.Before(first) && pa.Before(actual) {
			from = pa.AddDate(0, 0, 1)
		}
	}
	return from, to, nil
}

// prevYM 은 "YYYY-MM" 의 전달.
func prevYM(ym string) string {
	t, err := time.Parse("2006-01", ym)
	if err != nil {
		return "0000-01"
	}
	return t.AddDate(0, -1, 0).Format("2006-01")
}

// nextYM 은 "YYYY-MM" 의 다음 달.
func nextYM(ym string) string {
	t, err := time.Parse("2006-01", ym)
	if err != nil {
		return "9999-12"
	}
	return t.AddDate(0, 1, 0).Format("2006-01")
}

// PostDueSubscriptions 는 결제일이 지났는데 아직 등록되지 않은 정기결제 거래를 지금 만든다.
// 정기결제 화면의 "지금 반영" 버튼과 백그라운드 주기가 함께 쓴다.
func (a *App) PostDueSubscriptions() (AutoPostResult, error) {
	if err := a.ensure(); err != nil {
		return AutoPostResult{}, err
	}
	return a.postDue(time.Now())
}

// postDue 는 today 기준으로 밀린 정기결제를 따라잡는다(테스트에서 날짜를 바꿔 끼운다).
func (a *App) postDue(today time.Time) (AutoPostResult, error) {
	autoPostMu.Lock()
	defer autoPostMu.Unlock()

	out := AutoPostResult{Items: []AutoPostItem{}, Warnings: []string{}}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	curYM := today.Format("2006-01")

	subs, err := a.st.ListSubscriptions()
	if err != nil {
		return out, err
	}
	var auto []store.Subscription
	for _, s := range subs {
		if s.AutoPost && s.Active && s.AutoSince != "" {
			auto = append(auto, s)
		}
	}
	if len(auto) == 0 {
		return out, nil
	}

	cal, err := a.st.Calendar()
	if err != nil {
		return out, err
	}
	posts, err := a.st.SubscriptionPosts()
	if err != nil {
		return out, err
	}
	// 이미 어떤 정기결제 달에 연결된 거래는 다시 연결하지 않는다
	// (손으로 입력한 거래 하나가 두 달·두 정기결제를 동시에 채우면 안 된다).
	linked := map[int64]bool{}
	for _, byYM := range posts {
		for _, p := range byYM {
			if p.TransactionID != nil {
				linked[*p.TransactionID] = true
			}
		}
	}
	warnedYear := map[int]bool{}
	// 해지된 결제수단의 정기결제는 그래도 반영하되, 바꿀 수 있게 한 번 알려 준다.
	closedPM := map[int64]string{}
	if pms, err := a.st.ListPaymentMethods(); err == nil {
		for _, p := range pms {
			if p.IsClosed(today.Format("2006-01-02")) {
				closedPM[p.ID] = p.Name
			}
		}
	}
	warnedClosed := map[int64]bool{}

	// 달 단위로 처리한다. 같은 달에 같은 가맹점 정기결제가 여럿이면(LG U+ 회선 셋) 한꺼번에
	// 짝지어야 금액이 맞는 것끼리 묶인다. 정기결제마다 따로 찾으면 먼저 찾은 쪽이 엉뚱한
	// 회선의 요금을 가져가고, 남은 쪽이 같은 요금을 또 만든다(중복).
	start := curYM
	for _, s := range auto {
		if s.AutoSince < start {
			start = s.AutoSince
		}
	}
	// 따라잡는 개월 수 한도는 전체 반복에 걸리므로, 가장 오래된 시작 달이 아니라 "이번 달까지 닿는" 범위에서
	// 시작한다. 그러지 않으면 시작 달이 5년 넘게 지난 정기결제 하나 때문에 모든 자동 등록이 멈춘다.
	if cur, err := time.Parse("2006-01", curYM); err == nil {
		if floor := cur.AddDate(0, -(autoPostMaxMonths - 2), 0).Format("2006-01"); start < floor {
			start = floor
		}
	}
	// 다음 달 결제일이 이전 영업일로 당겨져 이미 지났을 수 있어 다음 달까지 본다
	// (결제일이 아직 안 온 달은 아래에서 건너뛴다).
	lastYM := nextYM(curYM)
	for i, ym := 0, start; ym <= lastYM && i < autoPostMaxMonths; i, ym = i+1, nextYM(ym) {
		type job struct {
			sub  store.Subscription
			item AutoPostItem
		}
		var jobs []job
		var wants []chargeWant
		first, _ := time.Parse("2006-01", ym)
		winFrom, winTo := first, first.AddDate(0, 1, -1)
		for _, sub := range auto {
			if ym < sub.AutoSince || !sub.DueIn(ym) {
				continue
			}
			if _, done := posts[sub.ID][ym]; done {
				continue
			}
			planned, actual, err := chargeDate(sub, ym, cal)
			if err != nil {
				return out, err
			}
			if actual.After(today) {
				continue // 결제일이 아직 안 옴
			}
			if y := actual.Year(); !holiday.Covered(y) && !warnedYear[y] {
				warnedYear[y] = true
				out.Warnings = append(out.Warnings, fmt.Sprintf(
					"%d년 공휴일 표가 없어 음력 공휴일·대체공휴일은 반영하지 못했습니다. 설정 → 공휴일에서 추가하세요.", y))
			}
			if sub.PaymentMethodID != nil && !warnedClosed[sub.ID] {
				if pmName, ok := closedPM[*sub.PaymentMethodID]; ok {
					warnedClosed[sub.ID] = true
					out.Warnings = append(out.Warnings, fmt.Sprintf(
						"%s 정기결제의 결제수단(%s)이 해지됐습니다", sub.Name, pmName))
				}
			}
			item := AutoPostItem{
				SubscriptionID: sub.ID, Name: sub.Name, YM: ym,
				PlannedDate: planned.Format("2006-01-02"),
				Date:        actual.Format("2006-01-02"),
				Amount:      sub.AmountAt(ym),
			}
			if !actual.Equal(planned) {
				item.Reason = cal.Reason(planned)
			}
			// 이미 입력된 결제를 찾는 기간: 그 달 1일 ~ 말일, 결제일이 다음 달로 밀렸거나
			// 전달로 당겨졌으면 그 날까지 넓힌다.
			from, to, err := chargeWindow(sub, ym, cal)
			if err != nil {
				return out, err
			}
			if to.After(winTo) {
				winTo = to
			}
			if from.Before(winFrom) {
				winFrom = from
			}
			jobs = append(jobs, job{sub, item})
			wants = append(wants, chargeWant{
				Sub: sub, Amount: item.Amount,
				From: from.Format("2006-01-02"), To: to.Format("2006-01-02"),
			})
		}
		if len(jobs) == 0 {
			continue
		}

		// 이미 손으로 입력해 둔 그 달 결제와 짝짓는다(정기결제 화면의 "빠짐" 판정과 같은 규칙).
		txs, err := a.st.ListTransactions(store.TxFilter{
			From: winFrom.Format("2006-01-02"), To: winTo.Format("2006-01-02"), Direction: "expense",
		})
		if err != nil {
			return out, err
		}
		assigned := assignCharges(wants, txs, linked)

		for _, j := range jobs {
			sub, item := j.sub, j.item
			match := assigned[sub.ID]
			t := store.Transaction{
				Date: item.Date, Amount: item.Amount, Direction: "expense",
				Merchant: sub.MatchTarget(), Memo: "정기결제 자동 등록 · " + sub.Name,
				CategoryID: sub.CategoryID, MemberID: sub.MemberID, PaymentMethodID: sub.PaymentMethodID,
			}
			var matchID int64
			if match != nil {
				matchID = match.ID
			}
			posted, txID, err := a.st.PostSubscription(sub.ID, ym, t, matchID)
			if err != nil {
				return out, err
			}
			if !posted {
				continue // 다른 PC 가 먼저 처리함
			}
			linked[txID] = true
			if match != nil {
				item.Matched = true
				item.Date = match.Date
				item.Amount = match.Amount
				out.Matched++
			} else {
				out.Created++
			}
			out.Items = append(out.Items, item)
		}
	}
	if out.Created > 0 || out.Matched > 0 {
		log.Printf("정기결제 자동 등록: 새로 %d건, 기존 거래 연결 %d건", out.Created, out.Matched)
	}
	return out, nil
}

// startAutoPostLoop 은 시작 직후 한 번, 이후 autoPostInterval 마다 자동 등록을 돌린다.
func (a *App) startAutoPostLoop() {
	a.autoPostDone = make(chan struct{})
	go func() {
		select {
		case <-time.After(3 * time.Second): // 시작 화면을 막지 않게 잠깐 뒤에
		case <-a.autoPostDone:
			return
		}
		run := func(when string) {
			if a.ensure() != nil {
				return // 연결 실패는 화면에 따로 뜬다
			}
			// 원본 거래 연결이 생기기 전에 거래에서 만든 정기결제를 원본과 잇는다(한 번이면 됨)
			if when == "시작" {
				if n, err := a.st.BackfillOriginLinks(); err != nil {
					logIf("정기결제 원본 거래 연결", err)
				} else if n > 0 {
					log.Printf("정기결제 원본 거래 %d건 연결", n)
				}
			}
			if _, err := a.postDue(time.Now()); err != nil {
				logIf("정기결제 자동 등록("+when+")", err)
			}
			// 외화 모으기: 환율을 (오래됐으면) 받고 매일 모으기·목표 환율 매수를 기록한다
			logIf("외화 모으기 자동 기록("+when+")", a.runFx(false))
			// 교통카드(K-패스): 출금일이 지난 달을 어림값으로 기록한다
			logIf("교통카드 자동 기록("+when+")", a.runTransit(time.Now()))
			// 목돈 바구니: 자동이체를 켠 바구니의 채우는 날을 기록한다
			logIf("바구니 자동 채움("+when+")", a.runBaskets(time.Now()))
		}
		run("시작")
		t := time.NewTicker(autoPostInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				run("주기")
			case <-a.autoPostDone:
				return
			}
		}
	}()
}
