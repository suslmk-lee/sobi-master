package store

import (
	"testing"
	"time"
)

// 삭제 취소: 원래 번호로 되살리고 교통카드 월 기록 연결도 돌아온다. 실패하면 아무것도 들어가지 않는다.
func TestRestoreDeletedDB(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.db.Exec(`TRUNCATE subscriptions, subscription_posts RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	old := nowFunc
	t.Cleanup(func() { nowFunc = old })
	nowFunc = func() time.Time { return time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC) }

	sub, err := st.SaveSubscription(Subscription{Name: "K-패스", Kind: KindTransit, Amount: 60000, BillingDay: 10, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.RunTransit(date("2026-11-20")); err != nil || n != 1 {
		t.Fatalf("자동 기록: %d %v", n, err)
	}
	months, _ := st.TransitMonths(sub.ID)
	txID := *months[0].TransactionID
	tx, _ := st.GetTransaction(txID)

	links, err := st.DeletedLinksFor([]int64{txID})
	if err != nil || len(links.Transit) != 1 {
		t.Fatalf("연결: %+v %v", links, err)
	}
	if err := st.DeleteTransaction(txID); err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreDeleted([]Transaction{tx}, links); err != nil {
		t.Fatal(err)
	}
	months, _ = st.TransitMonths(sub.ID)
	if months[0].TransactionID == nil || *months[0].TransactionID != txID {
		t.Fatalf("교통카드 연결이 돌아오지 않음: %+v", months[0])
	}
	// 실제 금액으로 확정해도 거래는 하나뿐
	if _, err := st.SaveTransitMonth(sub.ID, "2026-11", 70000, 14000); err != nil {
		t.Fatal(err)
	}
	var n int
	st.db.QueryRow(`SELECT COUNT(*) FROM transactions WHERE source = $1`, SourceTransit).Scan(&n)
	if n != 1 {
		t.Fatalf("교통카드 거래 %d건", n)
	}

	// 하나라도 못 넣으면(없는 카테고리) 앞의 거래도 넣지 않는다
	a, _ := st.AddTransaction(Transaction{Date: "2026-11-21", Amount: 1000, Direction: "expense", Merchant: "가"})
	ta, _ := st.GetTransaction(a)
	st.DeleteTransaction(a)
	bad := Transaction{ID: a + 1000, Date: "2026-11-21", Amount: 2000, Direction: "expense", Merchant: "나", CategoryID: ptrInt64(999999)}
	if err := st.RestoreDeleted([]Transaction{ta, bad}, DeletedLinks{}); err == nil {
		t.Fatal("없는 카테고리인데 성공함")
	}
	if _, err := st.GetTransaction(a); err == nil {
		t.Fatal("실패했는데 앞 거래가 들어감")
	}
	if err := st.RestoreDeleted([]Transaction{ta}, DeletedLinks{}); err != nil {
		t.Fatalf("다시 시도: %v", err)
	}
}

func ptrInt64(v int64) *int64 { return &v }

// 교통카드 추정 달: 실부담이 0 이 돼 앱이 거래를 지웠으면 다시 양수가 될 때 되살리고, 사용자가 지운 거래는 되살리지 않는다.
func TestTransitEstimateZeroAndBack(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.db.Exec(`TRUNCATE subscriptions, subscription_posts RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	old := nowFunc
	t.Cleanup(func() { nowFunc = old })
	nowFunc = func() time.Time { return time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC) }
	sub, _ := st.SaveSubscription(Subscription{Name: "K-패스", Kind: KindTransit, Amount: 60000, BillingDay: 10, Active: true})
	if n, err := st.RunTransit(date("2026-11-20")); err != nil || n != 1 {
		t.Fatalf("자동 기록: %d %v", n, err)
	}
	txOf := func() *int64 {
		ms, _ := st.TransitMonths(sub.ID)
		return ms[0].TransactionID
	}
	m, _ := st.TransitMonths(sub.ID)
	st.writeTransitMonth(sub, "2026-11", m[0].Date, 10000, 10000, true) // 0원 → 앱이 거래를 지움
	if txOf() != nil {
		t.Fatal("0원인데 거래가 남음")
	}
	st.writeTransitMonth(sub, "2026-11", m[0].Date, 50000, 10000, true) // 다시 40,000원
	id := txOf()
	if id == nil {
		t.Fatal("다시 양수인데 거래가 안 생김")
	}
	// 사용자가 지운 거래는 다시 어림해도 되살리지 않는다
	st.DeleteTransaction(*id)
	st.writeTransitMonth(sub, "2026-11", m[0].Date, 55000, 11000, true)
	if txOf() != nil {
		t.Fatal("사용자가 지운 거래가 되살아남")
	}
}
