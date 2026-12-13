package app

import (
	"testing"

	"sobi/internal/store"
)

// 분류 규칙은 지출에만: 환불(수입)을 분류해도 그 가게 지출 규칙이 바뀌지 않고, 수입은 지출 규칙으로 자동 분류되지 않는다.
func TestRulesIgnoreIncome(t *testing.T) {
	a := newTestApp(t)
	cats, _ := a.st.ListCategories()
	shop := categoryID(cats, "식비")
	other := categoryID(cats, "기타수입")
	if shop == 0 || other == 0 {
		t.Skip("기본 카테고리 없음")
	}
	// 지출을 분류해 규칙을 배운다
	if _, err := a.AddTransaction(store.Transaction{Date: "2026-11-01", Amount: 33000, Direction: "expense", Merchant: "쿠팡", CategoryID: &shop}); err != nil {
		t.Fatal(err)
	}
	// 같은 가게·비슷한 금액의 환불을 수입으로 분류
	id, err := a.AddTransaction(store.Transaction{Date: "2026-11-03", Amount: 32000, Direction: "income", Merchant: "쿠팡"})
	if err != nil {
		t.Fatal(err)
	}
	refund, _ := a.st.GetTransaction(id)
	if refund.AutoClassified || (refund.CategoryID != nil && *refund.CategoryID == shop) {
		t.Fatalf("수입이 지출 규칙으로 분류됨: %+v", refund)
	}
	refund.CategoryID = &other
	if err := a.ClassifyTransaction(refund); err != nil {
		t.Fatal(err)
	}
	// 다음 지출은 여전히 쇼핑
	id2, err := a.AddTransaction(store.Transaction{Date: "2026-12-01", Amount: 33500, Direction: "expense", Merchant: "쿠팡"})
	if err != nil {
		t.Fatal(err)
	}
	next, _ := a.st.GetTransaction(id2)
	if next.CategoryID == nil || *next.CategoryID != shop {
		t.Fatalf("지출 규칙이 덮어써짐: %+v", next.CategoryID)
	}
	// 금액을 비운 규칙은 저장되지 않는다
	if err := a.SaveRule(store.Rule{Merchant: "스타벅스", CategoryID: &shop}); err == nil {
		t.Error("0~0원 규칙이 저장됨")
	}
}
