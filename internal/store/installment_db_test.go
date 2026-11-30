package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// 할부: 지출 통계는 산 달 전액, 카드 청구(자금 계획·청구서 상세·남은 할부)는 회차별.
// 카드: 결제일 1일, 이용기간 19일~다음 달 18일.
//   - 9/25 120만 2개월 → 1회차 60만(9/19~10/18, 11/1 출금), 2회차 60만(10/19~11/18, 12/1 출금)
//   - 11/1 80만 3개월  → 266,668(12/1) · 266,666(1/1) · 266,666(2/1)
//   - 11/5 10만 일시불 → 12/1
func installmentFixture(t *testing.T) (*Store, int64, map[string]int64) {
	t.Helper()
	st := openTestStore(t)
	if _, err := st.db.Exec(`TRUNCATE subscriptions, subscription_posts, cash_balances, app_settings, custom_holidays RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	card, err := st.SavePaymentMethod(PaymentMethod{Name: "할부카드", Type: "card", BillingDay: 1, CycleStartDay: 1, StatementStartDay: 19})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	add := func(key, date string, amount int64, months int) {
		t.Helper()
		id, err := st.AddTransaction(Transaction{Date: date, Amount: amount, Direction: "expense", Merchant: key,
			PaymentMethodID: &card.ID, InstallmentMonths: months})
		if err != nil {
			t.Fatal(err)
		}
		ids[key] = id
	}
	add("노트북", "2026-09-25", 1200000, 2)
	add("가구", "2026-11-01", 800000, 3)
	add("마트", "2026-11-05", 100000, 0)
	return st, card.ID, ids
}

func TestInstallmentCashPlan(t *testing.T) {
	st, cardID, ids := installmentFixture(t)
	eq := func(name string, got, want interface{}) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %v want %v", name, got, want)
		}
	}

	// 지출 통계는 산 달 전액
	sum, err := st.MonthlySummary(2026, 11)
	if err != nil {
		t.Fatal(err)
	}
	eq("11월 총지출", sum.TotalExpense, int64(900000))

	plan, err := st.BuildCashPlan(date("2026-11-25"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq("NextDue", plan.NextDue, "2026-12-01")
	eq("NextDueTotal", plan.NextDueTotal, int64(600000+266668+100000))
	if len(plan.NextDueBills) != 1 {
		t.Fatalf("NextDueBills %d", len(plan.NextDueBills))
	}
	b := plan.NextDueBills[0]
	eq("bill.Installment", b.Installment, int64(866668))
	eq("bill.TxCount", b.TxCount, 3)
	eq("FollowingTotal", plan.FollowingTotal, int64(266666))
	// 쓰는 속도에는 할부를 넣지 않는다: 첫 사용 9/25 → 62일, 일시불 10만뿐. 남은 23일(11/26~12/18)
	// 266,666 + 100,000 × 23 / 62 = 266,666 + 37,096
	eq("FollowingProjected", plan.FollowingProjected, int64(303762))

	// 청구서 상세
	lines, err := st.CardBillTransactions(cardID, "2026-10-19", "2026-11-18")
	if err != nil {
		t.Fatal(err)
	}
	type line struct {
		merchant string
		seq      int
		bill     int64
	}
	got := []line{}
	var total int64
	for _, l := range lines {
		got = append(got, line{l.Merchant, l.InstallmentSeq, l.BillAmount})
		total += l.BillAmount
	}
	want := []line{{"노트북", 2, 600000}, {"가구", 1, 266668}, {"마트", 0, 100000}}
	if len(got) != len(want) {
		t.Fatalf("청구서 상세 %v", got)
	}
	for i := range want {
		eq("상세", got[i], want[i])
	}
	eq("상세 합계 = 청구액", total, b.Total)
	if lines[0].Amount != 1200000 {
		t.Errorf("상세의 거래 금액은 원래 금액이어야 함: %d", lines[0].Amount)
	}
	third, err := st.CardBillTransactions(cardID, "2026-12-19", "2027-01-18")
	if err != nil || len(third) != 1 || third[0].InstallmentSeq != 3 || third[0].BillAmount != 266666 {
		t.Errorf("3회차 청구서 %+v (%v)", third, err)
	}

	// 카드 탭: 남은 할부
	sts, err := st.CardStatuses(date("2026-11-25"))
	if err != nil {
		t.Fatal(err)
	}
	var cs CardStatus
	for _, s := range sts {
		if s.Card.ID == cardID {
			cs = s
		}
	}
	eq("남은 할부", cs.InstallmentLeft, int64(800000+600000))
	eq("남은 할부 건수", cs.InstallmentCount, 2)
	eq("마지막 출금", cs.InstallmentLast, "2027-02-01")

	// 가구 할부를 12/10 에 미리 갚음 → 12/1 1회차는 그대로, 2·3회차는 갚은 것
	if err := st.SetPaidAt([]int64{ids["가구"]}, "2026-12-10"); err != nil {
		t.Fatal(err)
	}
	sts, _ = st.CardStatuses(date("2026-11-25"))
	for _, s := range sts {
		if s.Card.ID == cardID {
			cs = s
		}
	}
	eq("선결제 뒤 남은 할부", cs.InstallmentLeft, int64(266668+600000))
	eq("선결제 뒤 마지막 출금", cs.InstallmentLast, "2026-12-01")
	plan, _ = st.BuildCashPlan(date("2026-11-25"), nil, nil)
	eq("선결제 뒤 NextDueTotal", plan.NextDueTotal, int64(966668))
	eq("선결제 뒤 FollowingTotal", plan.FollowingTotal, int64(0))
	pre, err := st.installmentPrepaid("2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	eq("12/10 에 통장에서 나간 선결제", pre, int64(533332))
}

func TestInstallmentSaveAndBackup(t *testing.T) {
	st, _, ids := installmentFixture(t)
	get := func() Transaction {
		t.Helper()
		tx, err := st.GetTransaction(ids["가구"])
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	tx := get()
	if tx.InstallmentMonths != 3 || tx.InstallmentRateBP != 0 {
		t.Fatalf("저장된 할부 %d개월 %dbp", tx.InstallmentMonths, tx.InstallmentRateBP)
	}
	// 다른 칸만 고쳐도 할부는 그대로(목록에서 읽은 거래를 그대로 넘기는 경로)
	tx.Memo = "소파"
	tx.InstallmentRateBP = 1590
	if err := st.UpdateTransaction(tx); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.InstallmentMonths != 3 || got.InstallmentRateBP != 1590 || got.Memo != "소파" {
		t.Errorf("수정 뒤 %d개월 %dbp %q", got.InstallmentMonths, got.InstallmentRateBP, got.Memo)
	}

	path := filepath.Join(t.TempDir(), "backup.db")
	if _, err := st.BackupToSQLite(path); err != nil {
		t.Fatal(err)
	}
	lite, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer lite.Close()
	var m, r int
	if err := lite.QueryRow(`SELECT installment_months, installment_rate_bp FROM transactions WHERE id = ?`, ids["가구"]).Scan(&m, &r); err != nil || m != 3 || r != 1590 {
		t.Errorf("백업의 할부 %d개월 %dbp (%v)", m, r, err)
	}

	// 지출이 아니게 바꾸거나 일시불로 바꾸면 할부 칸은 둘 다 0
	tx = get()
	tx.Direction = "transfer"
	if err := st.UpdateTransaction(tx); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.InstallmentMonths != 0 || got.InstallmentRateBP != 0 {
		t.Errorf("이체로 바꾼 뒤 %d개월 %dbp", got.InstallmentMonths, got.InstallmentRateBP)
	}
	// 스키마가 잘못된 값을 막는다
	if _, err := st.db.Exec(`UPDATE transactions SET installment_months = 1 WHERE id = $1`, ids["마트"]); err == nil {
		t.Error("1개월 할부가 저장됨")
	}
}
