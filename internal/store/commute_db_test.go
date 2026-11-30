package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// 출퇴근 일정: 저장(예상 요금 자동) → 출금일이 지나면 전달 출근일로 어림 → 예외일을 바꾸면 추정 달만 다시 어림
// → 확정한 달은 그대로 → 달력·화면 자료 → 백업.
func TestCommuteDB(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.db.Exec(`TRUNCATE subscriptions, subscription_posts, custom_holidays RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	old := nowFunc
	t.Cleanup(func() { nowFunc = old })
	nowFunc = func() time.Time { return time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC) }
	today := date("2027-01-15")

	kbank, err := st.AddPaymentMethod("K뱅크 K-패스", "card")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSubscription(Subscription{Name: "K-패스", Kind: KindTransit, Active: true, CommuteFare: 2150}); err == nil {
		t.Fatal("출근 요일 없이 저장됨")
	}
	in := commuteSub()
	in.PaymentMethodID = &kbank.ID
	in.CommuteWeekdays = "4321"
	sub, err := st.SaveSubscription(in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSubscription(sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 예상 요금 자동: 4요일 × 52 ÷ 12 = 17일 × 4,300
	if got.Amount != 73100 || got.CommuteWeekdays != "1234" || got.CommuteTrips != 2 || got.RefundRateBP != 2000 || got.RefundBase != 62000 {
		t.Fatalf("저장: %+v", got)
	}

	// 1/10 출금(12월 이용분): 19일 81,700, 환급 19,700 → 실부담 62,000
	if n, err := st.RunTransit(today); err != nil || n != 1 {
		t.Fatalf("자동 기록: %d %v", n, err)
	}
	check := func(name string, fare, refund int64, estimated bool) {
		t.Helper()
		months, err := st.TransitMonths(sub.ID)
		if err != nil || len(months) != 1 {
			t.Fatalf("%s: %v %+v", name, err, months)
		}
		m := months[0]
		if m.YM != "2027-01" || m.Fare != fare || m.Refund != refund || m.Estimated != estimated || m.TransactionID == nil {
			t.Fatalf("%s: %+v", name, m)
		}
		tx, err := st.GetTransaction(*m.TransactionID)
		if err != nil || tx.Amount != fare-refund {
			t.Fatalf("%s 거래: %+v %v", name, tx, err)
		}
	}
	check("처음 어림", 81700, 19700, true)

	// 12/1 안 나감 → 18일 77,400, 환급 정률 15,480
	if err := st.SetCommuteDay(sub.ID, "2026-12-01", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RunTransit(today); err != nil {
		t.Fatal(err)
	}
	check("12/1 뺌", 77400, 15480, true)
	// 12/4(금) 나감 → 다시 19일
	if err := st.SetCommuteDay(sub.ID, "2026-12-04", "on"); err != nil {
		t.Fatal(err)
	}
	st.RunTransit(today)
	check("12/4 더함", 81700, 19700, true)
	// 일정대로 돌리면 예외가 지워진다
	if err := st.SetCommuteDay(sub.ID, "2026-12-04", "auto"); err != nil {
		t.Fatal(err)
	}
	if over, _ := st.commuteOverrides(sub.ID); len(over) != 1 || over["2026-12-01"] {
		t.Fatalf("예외일: %v", over)
	}
	if err := st.SetCommuteDay(sub.ID, "2026-12-02", "on"); err != nil { // 원래 출근일 → 예외로 남기지 않음
		t.Fatal(err)
	}
	if over, _ := st.commuteOverrides(sub.ID); len(over) != 1 {
		t.Fatalf("일정과 같은 값이 남음: %v", over)
	}
	st.RunTransit(today)
	check("12/4 되돌림", 77400, 15480, true)

	// 실제 금액으로 확정한 달은 예외일을 바꿔도 그대로
	if _, err := st.SaveTransitMonth(sub.ID, "2027-01", 80000, 16000); err != nil {
		t.Fatal(err)
	}
	st.SetCommuteDay(sub.ID, "2026-12-03", "off")
	st.RunTransit(today)
	check("확정 뒤", 80000, 16000, false)

	// 거래내역 달력: 12월 17일(12/1·12/3 뺌), 1월 출금은 확정
	cals, err := st.CommuteCalendar("2026-12", today)
	if err != nil || len(cals) != 1 {
		t.Fatalf("달력: %v %+v", err, cals)
	}
	c := cals[0]
	if c.Usage.Days != 17 || c.DailyFare != 4300 || !c.Confirmed || len(c.Days) != 31 {
		t.Errorf("달력 12월: %d일 하루 %d 확정 %v", c.Usage.Days, c.DailyFare, c.Confirmed)
	}
	off := 0
	for _, d := range c.Days {
		if d.Override && !d.Commute {
			off++
		}
	}
	if off != 2 {
		t.Errorf("안 나간 날 표시 %d", off)
	}

	// 화면 자료: 다음 출금 2/10(1월 이용분 16일 68,800, 환급 13,760), 이번 달은 1/15까지 8일 지남
	book, err := st.TransitBook(today)
	if err != nil || len(book) != 1 {
		t.Fatalf("화면: %v", err)
	}
	b := book[0]
	if b.NextYM != "2027-02" || b.EstFare != 68800 || b.EstRefund != 13760 || b.NextUsage == nil || b.NextUsage.Days != 16 {
		t.Errorf("다음 출금: %s %d %d %+v", b.NextYM, b.EstFare, b.EstRefund, b.NextUsage)
	}
	if b.CurUsage == nil || b.CurUsage.YM != "2027-01" || b.CurUsage.DaysSoFar != 8 || b.CurUsage.ChargeDate != "2027-02-10" {
		t.Errorf("이번 달: %+v", b.CurUsage)
	}

	// 백업에 일정과 예외일이 들어간다
	path := filepath.Join(t.TempDir(), "backup.db")
	if _, err := st.BackupToSQLite(path); err != nil {
		t.Fatal(err)
	}
	lite, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer lite.Close()
	var fare int64
	var wd string
	var n int
	if err := lite.QueryRow(`SELECT commute_fare, commute_weekdays FROM subscriptions WHERE id = ?`, sub.ID).Scan(&fare, &wd); err != nil || fare != 2150 || wd != "1234" {
		t.Errorf("백업 일정: %d %q %v", fare, wd, err)
	}
	if err := lite.QueryRow(`SELECT COUNT(*) FROM transit_commute_days`).Scan(&n); err != nil || n != 2 {
		t.Errorf("백업 예외일: %d %v", n, err)
	}
}
