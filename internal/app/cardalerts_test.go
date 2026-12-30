package app

import (
	"testing"

	"sobi/internal/store"
)

func TestCardAlerts(t *testing.T) {
	a := newTestApp(t)
	if _, err := a.st.DB().Exec(`TRUNCATE card_alerts`); err != nil {
		t.Fatal(err)
	}
	card, err := a.SaveCard(store.PaymentMethod{Name: "삼성 알림시험", Type: "card", Issuer: "삼성카드"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.SaveCard(store.PaymentMethod{Name: "알림시험 둘째", Type: "card", Issuer: "가나은행"})
	if err != nil {
		t.Fatal(err)
	}
	send := func(key, kind, cardName, merchant string, amount int64) store.CardAlert {
		t.Helper()
		out, err := a.AddCardAlert(store.CardAlert{Key: key, Kind: kind, Date: "2026-12-10", Time: "12:30", Amount: amount, Card: cardName, Merchant: merchant})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	count := func() (n int) {
		t.Helper()
		if err := a.st.DB().QueryRow(`SELECT COUNT(*) FROM transactions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	want := func(got store.CardAlert, status string, txs int) {
		t.Helper()
		if got.Status != status || count() != txs {
			t.Fatalf("상태 %s(%s), 거래 %d건 — 기대 %s, %d건", got.Status, got.Reason, count(), status, txs)
		}
	}

	first := send("k1", "approve", "삼성카드", "커피", 4500)
	want(first, "posted", 1)
	if first.PaymentMethodID == nil || *first.PaymentMethodID != card.ID {
		t.Fatalf("카드사로 카드를 찾지 못함: %+v", first)
	}
	want(send("k1", "approve", "삼성카드", "커피", 4500), "posted", 1) // 같은 알림
	want(send("k2", "approve", "삼성카드", "커피", 4500), "posted", 2) // 같은 날 같은 금액을 또 씀

	// 손으로 먼저 적은 거래와 겹치면 확인 대기
	if _, err := a.AddTransaction(store.Transaction{Date: "2026-12-10", Amount: 9900, Direction: "expense", Merchant: "점심", PaymentMethodID: &card.ID}); err != nil {
		t.Fatal(err)
	}
	dup := send("k3", "approve", "삼성카드", "식당", 9900)
	want(dup, "pending", 3)
	if _, err := a.ResolveCardAlert(dup.ID, "dismiss", 0); err != nil {
		t.Fatal(err)
	}

	// 모르는 카드는 한 번 골라 주면 다음부터 자동
	unk := send("k4", "approve", "다라카드", "서점", 12000)
	want(unk, "pending", 3)
	done, err := a.ResolveCardAlert(unk.ID, "add", other.ID)
	if err != nil {
		t.Fatal(err)
	}
	want(done, "posted", 4)
	if _, err := a.ResolveCardAlert(unk.ID, "add", other.ID); err == nil {
		t.Fatal("같은 알림을 두 번 등록함")
	}
	next := send("k5", "approve", "다라카드", "서점", 13000)
	want(next, "posted", 5)
	if *next.PaymentMethodID != other.ID {
		t.Fatal("골라 준 카드를 기억하지 못함")
	}

	// 취소: 원래 거래를 찾아 두고, 확인해야 지운다
	cancel := send("k6", "cancel", "다라카드", "서점", 13000)
	want(cancel, "pending", 5)
	if cancel.TransactionID == nil || *cancel.TransactionID != *next.TransactionID {
		t.Fatalf("취소된 거래를 찾지 못함: %+v", cancel)
	}
	if done, err = a.ResolveCardAlert(cancel.ID, "cancel", 0); err != nil {
		t.Fatal(err)
	}
	want(done, "dismissed", 4)

	want(send("k7", "unknown", "삼성카드", "해외", 0), "pending", 4)
	if list, err := a.ListCardAlerts(); err != nil || len(list) != 1 {
		t.Fatalf("확인 대기 %d건, 기대 1건 (%v)", len(list), err)
	}
}
