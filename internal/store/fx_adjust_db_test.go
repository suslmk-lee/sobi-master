package store

import (
	"math"
	"testing"
)

// 금액 맞추기: 차이만큼 한 건, 평균 환율 그대로, 손익·산/판 원화·자금 계획에는 안 들어감.
func TestAdjustFxHoldingDB(t *testing.T) {
	st := openTestStore(t)
	if err := st.SaveFxRates("2026-11-10", map[string]float64{"USD": 1400}, "test"); err != nil {
		t.Fatal(err)
	}
	// $1,000 처음 잔고(1,300원) + $100 매수(1,350원) → 평균 1,304.55원
	if _, err := st.SaveFxTrade(FxTrade{Date: "2026-11-01", Currency: "USD", Side: "buy", Amount: 100000, Rate: 1300, Source: FxOpening}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveFxTrade(FxTrade{Date: "2026-11-05", Currency: "USD", Side: "buy", Amount: 10000, Rate: 1350}); err != nil {
		t.Fatal(err)
	}
	pos := func() FxPosition {
		t.Helper()
		ov, err := st.GetFxOverview()
		if err != nil || len(ov.Positions) != 1 {
			t.Fatalf("보유: %v %+v", err, ov.Positions)
		}
		return ov.Positions[0]
	}
	avg := pos().AvgRate

	// 실제는 $1,050 → $50 줄임(해외에서 씀)
	adj, err := st.AdjustFxHolding("USD", "2026-11-10", 105000, 0, "여행에서 씀")
	if err != nil {
		t.Fatal(err)
	}
	if adj.Side != "sell" || adj.Amount != 5000 || adj.Source != FxAdjust {
		t.Fatalf("맞추기 기록: %+v", adj)
	}
	p := pos()
	if p.Amount != 105000 || p.Realized != 0 || p.Sold != 0 || p.Bought != 1435000 || math.Abs(p.AvgRate-avg) > 0.01 {
		t.Errorf("줄인 뒤: %+v (평균 %.4f)", p, avg)
	}
	// 통장에서 오간 원화가 아니다: 11/5 매수만
	if net, err := st.fxNetSpent("2026-11-02", "2026-11-30"); err != nil || net != 135000 {
		t.Errorf("자금 계획 외화: %d %v", net, err)
	}
	if _, err := st.AdjustFxHolding("USD", "2026-11-10", 105000, 0, ""); err == nil {
		t.Error("같은 금액인데 기록됨")
	}
	// 이자로 $50 늘어남 → 다시 $1,100, 평균 그대로
	if adj, err = st.AdjustFxHolding("USD", "2026-11-11", 110000, 0, ""); err != nil || adj.Side != "buy" || adj.Amount != 5000 {
		t.Fatalf("늘림: %+v %v", adj, err)
	}
	if p = pos(); p.Amount != 110000 || math.Abs(p.AvgRate-avg) > 0.01 || p.Bought != 1435000 {
		t.Errorf("늘린 뒤: %+v", p)
	}
	// 금액은 그대로, 토스의 평균 환율 1,380원에 맞춤 → 원가 1,518,000, 지금 1,400원으로 손익 +22,000
	if adj, err = st.AdjustFxHolding("USD", "2026-11-12", 110000, 1380, "토스 평균"); err != nil || adj.Amount != 0 {
		t.Fatalf("평균 환율만: %+v %v", adj, err)
	}
	if p = pos(); p.Amount != 110000 || p.Cost != 1518000 || p.Unrealized != 22000 || p.Realized != 0 || p.Bought != 1435000 {
		t.Errorf("평균 환율 맞춘 뒤: %+v", p)
	}
	// 그 뒤 일반 매수는 맞춘 원가 위에 쌓인다: $100 @1,400 → 원가 1,658,000
	if _, err := st.SaveFxTrade(FxTrade{Date: "2026-11-13", Currency: "USD", Side: "buy", Amount: 10000, Rate: 1400}); err != nil {
		t.Fatal(err)
	}
	if p = pos(); p.Amount != 120000 || p.Cost != 1658000 {
		t.Errorf("맞춘 뒤 매수: %+v", p)
	}
	if _, err := st.AdjustFxHolding("USD", "2026-11-13", 120000, 0, ""); err == nil {
		t.Error("바뀌는 것이 없는데 기록됨")
	}
	// 가진 적 없고 환율도 모르는 통화는 맞출 수 없다
	if _, err := st.AdjustFxHolding("JPY", "2026-11-10", 1000, 0, ""); err == nil {
		t.Error("환율 없이 기록됨")
	}
}
