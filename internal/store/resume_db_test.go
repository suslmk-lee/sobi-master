package store

import (
	"testing"
	"time"
)

// 껐다 다시 켠 정기결제·외화 계획은 꺼 둔 기간을 소급해 기록하지 않는다.
func TestResumeDoesNotBackfill(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.db.Exec(`TRUNCATE subscriptions, subscription_posts RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	old := nowFunc
	t.Cleanup(func() { nowFunc = old })
	setNow := func(s string) { d := date(s); nowFunc = func() time.Time { return d } }

	// 정기결제: 10월에 자동 등록을 켜고 11월에 끔 → 3월에 다시 켜면 시작 달이 3월
	setNow("2026-10-05")
	sub, err := st.SaveSubscription(Subscription{Name: "넷플릭스", Amount: 17000, BillingDay: 10, Active: true, AutoPost: true})
	if err != nil || sub.AutoSince != "2026-10" {
		t.Fatalf("저장: %+v %v", sub, err)
	}
	setNow("2026-11-20")
	sub.Active = false
	if sub, err = st.SaveSubscription(sub); err != nil {
		t.Fatal(err)
	}
	setNow("2027-03-02")
	sub.Active = true
	if sub, err = st.SaveSubscription(sub); err != nil || sub.AutoSince != "2027-03" {
		t.Fatalf("다시 켬: %q %v", sub.AutoSince, err)
	}
	// 켜진 채 고치면 시작 달은 그대로
	sub.Amount = 18000
	if sub, err = st.SaveSubscription(sub); err != nil || sub.AutoSince != "2027-03" {
		t.Fatalf("고침: %q %v", sub.AutoSince, err)
	}

	// 외화 매일 모으기: 12/2 에 끄고 12/10 에 다시 켜면 12/10 하루만 산다
	if err := st.SaveFxRates("2026-12-01", map[string]float64{"USD": 1400}, "test"); err != nil {
		t.Fatal(err)
	}
	setNow("2026-12-01")
	p, err := st.SaveFxPlan(FxPlan{Kind: "daily", Currency: "USD", Unit: "krw", Amount: 10000, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.RunFxPlans(nowFunc()); err != nil || n != 1 {
		t.Fatalf("첫날: %d %v", n, err)
	}
	setNow("2026-12-02")
	p.Active = false
	if p, err = st.SaveFxPlan(p); err != nil {
		t.Fatal(err)
	}
	setNow("2026-12-10")
	p.Active = true
	if _, err = st.SaveFxPlan(p); err != nil {
		t.Fatal(err)
	}
	if n, err := st.RunFxPlans(nowFunc()); err != nil || n != 1 {
		t.Fatalf("다시 켠 날: %d건 (1건이어야 함) %v", n, err)
	}
}
