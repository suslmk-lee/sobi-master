package store

import (
	"path/filepath"
	"testing"
)

// 지역화폐: 할인 충전 → 잔액·한도·아낀 돈 → 사용 → 자금 계획(충전만 통장에서 빠짐) → 권장 충전 → 잔액 맞추기 → 백업.
func TestLocalWalletDB(t *testing.T) {
	st := openTestStore(t)
	today := date("2027-01-20")
	w, err := st.SaveLocalWallet(LocalWallet{Name: "시험페이", RateBP: 800, HolidayRateBP: 1500, HolidayMonths: "2027-09, 2027-02",
		MonthlyLimit: 500000, HoldLimit: 1000000, OpeningBalance: 77600, OpeningDate: "2027-01-01", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if w.HolidayMonths != "2027-02,2027-09" || w.RateFor("2027-02") != 1500 || w.RateFor("2027-01") != 800 {
		t.Fatalf("할인율: %+v", w)
	}
	if _, err := st.SaveLocalWallet(LocalWallet{Name: "시험페이", OpeningDate: "2027-01-01"}); err == nil {
		t.Fatal("같은 지역화폐가 두 번 만들어짐")
	}
	if err := st.DeletePaymentMethod(w.PaymentMethodID); err == nil {
		t.Fatal("지갑이 쓰는 결제수단이 지워짐")
	}
	if _, err := st.SaveWalletCharge(WalletEntry{WalletID: w.ID, Date: "2027-01-01", Amount: 500000, Paid: 500001}); err == nil {
		t.Fatal("충전액보다 많이 냄")
	}
	charge, err := st.SaveWalletCharge(WalletEntry{WalletID: w.ID, Date: "2027-01-01", Amount: 500000, Paid: 460000})
	if err != nil {
		t.Fatal(err)
	}
	get := func() WalletStatus {
		t.Helper()
		list, err := st.WalletStatuses(today)
		if err != nil || len(list) != 1 {
			t.Fatalf("%v %v", list, err)
		}
		return list[0]
	}
	if s := get(); s.Balance != 577600 || s.Room != 0 || s.SavedMonth != 40000 || s.ChargedMonth != 500000 {
		t.Fatalf("충전 뒤: %+v", s)
	}

	add := func(d, merchant, memo string, amount int64, pm *int64) {
		t.Helper()
		if _, err := st.AddTransaction(Transaction{Date: d, Amount: amount, Direction: "expense", Merchant: merchant, Memo: memo, PaymentMethodID: pm, Source: "manual"}); err != nil {
			t.Fatal(err)
		}
	}
	add("2027-01-05", "학원", "", 170000, &w.PaymentMethodID)
	add("2026-10-15", "학원", "시험페이", 170000, nil) // 지갑을 만들기 전: 메모로 적어 둔 것
	add("2026-11-15", "학원", "", 170000, nil)
	add("2026-12-15", "학원", "", 260000, nil)
	add("2026-12-20", "다른 가게", "", 999999, nil)
	s := get()
	if s.Balance != 407600 || s.SpentMonth != 170000 || s.Usual != 200000 || s.Suggest != 0 {
		t.Fatalf("사용 뒤: %+v", s)
	}
	if len(s.Places) != 1 || s.Places[0].Total != 600000 || s.Places[0].Other != 430000 {
		t.Fatalf("가맹점: %+v", s.Places)
	}

	// 생활비 통장에서는 충전하며 낸 46만 원만 빠지고, 지갑으로 쓴 돈은 빠지지 않는다
	adj, err := st.balanceAdjust("2026-12-31", today, nil)
	if err != nil || adj != 0 {
		t.Fatalf("통장 흐름 %d %v", adj, err)
	}
	if n, err := st.walletMainFlow("2026-12-31", "2027-01-20"); err != nil || n != 460000 {
		t.Fatalf("충전으로 나간 돈 %d %v", n, err)
	}

	// 자금 계획 전체: 100만 − 46만, 지갑으로 나가는 정기결제는 통장 일정에 없다
	if _, err := st.AddCashBalance("2026-12-31", 1000000, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSubscription(Subscription{Name: "지갑 정기결제", Amount: 10000, Cycle: "monthly", BillingDay: 25, Active: true, PaymentMethodID: &w.PaymentMethodID}); err != nil {
		t.Fatal(err)
	}
	plan, err := st.BuildCashPlan(today, nil, nil)
	if err != nil || plan.BalanceNow != 540000 || plan.WalletAdjust != -460000 {
		t.Fatalf("자금 계획 %d %d %v", plan.BalanceNow, plan.WalletAdjust, err)
	}
	for _, e := range plan.Events {
		if e.Label == "지갑 정기결제" {
			t.Fatal("지갑 정기결제가 통장 일정에 있음")
		}
	}

	// 잔액 맞추기, 다음 달에는 한도가 다시 생기고 모자란 만큼 권한다
	if err := st.AdjustWallet(w.ID, 45000, today); err != nil {
		t.Fatal(err)
	}
	if s := get(); s.Balance != 45000 || s.SavedTotal != 40000 {
		t.Fatalf("맞춘 뒤: %+v", s)
	}
	today = date("2027-02-03")
	if s := get(); s.RateBP != 1500 || s.Room != 500000 || s.Suggest != 160000 { // (170000+260000+170000)/3 − 45000 → 만 원 올림
		t.Fatalf("다음 달: %+v", s)
	}

	counts, err := st.BackupToSQLite(filepath.Join(t.TempDir(), "b.db"))
	if err != nil || counts["local_wallets"] != 1 || counts["local_wallet_entries"] != 2 {
		t.Fatalf("백업 %v %v", counts, err)
	}
	if err := st.DeleteWalletEntry(charge.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteLocalWallet(w.ID); err != nil {
		t.Fatal(err)
	}
}

func TestWalletRoomAndSuggest(t *testing.T) {
	w := LocalWallet{RateBP: 800, MonthlyLimit: 500000, HoldLimit: 1000000, OpeningBalance: 800000, OpeningDate: "2027-01-01"}
	if s := buildWalletStatus(w, nil, 0, 0, nil, date("2027-01-02")); s.Room != 200000 {
		t.Errorf("보유 한도: %d", s.Room)
	}
	w.OpeningBalance = 0
	if s := buildWalletStatus(w, nil, 0, 0, []WalletPlace{{Total: 3000000}}, date("2027-01-02")); s.Suggest != 500000 {
		t.Errorf("월 한도까지만 권함: %d", s.Suggest)
	}
	if s := buildWalletStatus(LocalWallet{OpeningDate: "2027-01-01"}, nil, 0, 0, nil, date("2027-01-02")); s.Room != -1 {
		t.Errorf("한도 없음: %d", s.Room)
	}
}
