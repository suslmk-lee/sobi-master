package store

import (
	"testing"
	"time"

	"sobi/internal/holiday"
)

// 아직 시작 안 한 이용기간의 예상액은 그 기간의 날만 센다(앞 청구서가 예상한 날과 겹치지 않게).
func TestBillProjectionStartsAtPeriod(t *testing.T) {
	pm := PaymentMethod{ID: 1, Name: "A", Type: "card", BillingDay: 1, StatementStartDay: 19}
	c := &billCtx{
		cal:   holiday.New(nil),
		today: date("2026-11-12"),
		// 8/1 부터 써서 최근 창은 90일, 그동안 900,000원 → 하루 10,000원
		days:   map[int64][]cardDay{1: {{Date: "2026-08-15", Total: 900000, Count: 1}}},
		first:  map[int64]string{1: "2026-08-01"},
		recent: map[int64]recentSpend{},
	}
	// 1/1 청구서는 11/19~12/18: 30일 × 10,000
	if b := c.bill(pm, 2027, time.January); b.PeriodStart != "2026-11-19" || b.Projected != 300000 {
		t.Errorf("1/1 청구서: %s~%s 예상 %d (300,000 이어야 함)", b.PeriodStart, b.PeriodEnd, b.Projected)
	}
	// 지금 열려 있는 12/1 청구서(10/19~11/18)는 내일부터 6일
	if b := c.bill(pm, 2026, time.December); b.Projected != 60000 {
		t.Errorf("12/1 청구서 예상 %d (60,000 이어야 함)", b.Projected)
	}
}

// 이미 출금된 일시불을 나중에 '납부 처리'해도 통장 잔액에서 다시 빼지 않고, 청구서에서도 그대로 청구된 것으로 본다.
// 잔액을 적은 날 출금된 카드값은 일정에서 다시 빼지 않는다.
func TestLatePaidAtAndBalanceDay(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.db.Exec(`TRUNCATE subscriptions, subscription_posts, cash_balances, app_settings, custom_holidays RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	card, err := st.SavePaymentMethod(PaymentMethod{Name: "A카드", Type: "card", BillingDay: 1, CycleStartDay: 1, StatementStartDay: 19})
	if err != nil {
		t.Fatal(err)
	}
	// 10/10 사용 → 9/19~10/18 기간 → 11/1(일) → 11/2 출금
	id, _ := st.AddTransaction(Transaction{Date: "2026-10-10", Amount: 200000, Direction: "expense", Merchant: "x", PaymentMethodID: &card.ID})
	if err := st.SetPaidAt([]int64{id}, "2026-11-20"); err != nil {
		t.Fatal(err)
	}
	if pre, err := st.cardPrepaid("2026-11-05", "2026-11-25"); err != nil || pre != 0 {
		t.Errorf("출금 뒤 납부 처리한 것을 통장에서 또 뺌: %d %v", pre, err)
	}
	lines, err := st.CardBillTransactions(card.ID, "2026-09-19", "2026-10-18")
	if err != nil || len(lines) != 1 || lines[0].BillPrepaid || lines[0].BillAmount != 200000 {
		t.Errorf("청구서 상세: %+v %v", lines, err)
	}
	// 출금 전에 갚았으면 선결제
	if err := st.SetPaidAt([]int64{id}, "2026-10-25"); err != nil {
		t.Fatal(err)
	}
	if pre, _ := st.cardPrepaid("2026-10-20", "2026-10-31"); pre != 200000 {
		t.Errorf("출금 전 선결제: %d", pre)
	}

	// 12/1(화) 출금 청구서: 잔액을 12/1 에 적었으면 일정에서 빼지 않는다
	if _, err := st.AddTransaction(Transaction{Date: "2026-11-05", Amount: 50000, Direction: "expense", Merchant: "y", PaymentMethodID: &card.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddCashBalance("2026-12-01", 1000000, ""); err != nil {
		t.Fatal(err)
	}
	plan, err := st.BuildCashPlan(date("2026-12-01"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range plan.Events {
		if ev.Kind == "card" && ev.Date == "2026-12-01" {
			t.Errorf("잔액을 적은 날 출금된 카드값이 일정에 또 있음: %+v", ev)
		}
	}
}
