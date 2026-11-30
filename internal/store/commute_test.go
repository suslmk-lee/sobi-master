package store

import (
	"testing"

	"sobi/internal/holiday"
)

// 편도 2,150원 · 하루 2번 · 월~목 출근, K-패스 일반(정률 20%, 정액형 기준 62,000원).
func commuteSub() Subscription {
	return Subscription{
		Kind: KindTransit, Name: "K-패스", BillingDay: 10, DayRule: "day", HolidayRule: "next", Active: true,
		CommuteFare: 2150, CommuteTrips: 2, CommuteWeekdays: "1234", RefundRateBP: 2000, RefundBase: 62000,
	}
}

func TestNormWeekdays(t *testing.T) {
	for in, want := range map[string]string{"4321": "1234", "1,2,3,4": "1234", "66x0": "06", "": "", "789": ""} {
		if got := normWeekdays(in); got != want {
			t.Errorf("normWeekdays(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCommuteUsage(t *testing.T) {
	cal := holiday.New(nil)
	sub := commuteSub()
	cases := []struct {
		ym           string
		days         int
		fare, refund int64
	}{
		// 12월: 월~목 19일, 성탄절은 금요일이라 영향 없음. 81,700 → 정액형(19,700)이 정률(16,340)보다 큼
		{"2026-12", 19, 81700, 19700},
		// 1월: 신정은 금요일. 16일 68,800 → 정률 13,760
		{"2027-01", 16, 68800, 13760},
		// 2월: 설 대체공휴일 2/8(월) 빠짐. 15일 64,500 → 정률 12,900
		{"2027-02", 15, 64500, 12900},
	}
	for _, c := range cases {
		u := commuteUsage(sub, c.ym, cal, nil, "")
		if u.Days != c.days || u.Trips != 2*c.days || u.Fare != c.fare || u.Refund != c.refund {
			t.Errorf("%s: %d일 %d회 %d원 환급 %d", c.ym, u.Days, u.Trips, u.Fare, u.Refund)
		}
	}
	// 2월 대체공휴일은 '출근 요일인데 공휴일'로 표시된다
	for _, d := range commuteMonth(sub, "2027-02", cal, nil) {
		if d.Date == "2027-02-08" && (d.Commute || d.Holiday == "") {
			t.Errorf("2/8: %+v", d)
		}
	}

	// 예외일: 12/1(화) 안 나감, 12/4(금) 나감 → 19일 그대로, 12/1 만 빼면 18일
	over := map[string]bool{"2026-12-01": false, "2026-12-04": true}
	if u := commuteUsage(sub, "2026-12", cal, over, "2026-12-04"); u.Days != 19 || u.DaysSoFar != 3 {
		t.Errorf("예외일 반영: %d일 (지난 %d일)", u.Days, u.DaysSoFar)
	}
	if u := commuteUsage(sub, "2026-12", cal, map[string]bool{"2026-12-01": false}, ""); u.Days != 18 || u.Fare != 77400 || u.Refund != 15480 {
		t.Errorf("12/1 뺌: %d일 %d원 환급 %d", u.Days, u.Fare, u.Refund)
	}
	// 일정과 같은 예외는 표시하지 않는다
	for _, d := range commuteMonth(sub, "2026-12", cal, map[string]bool{"2026-12-02": true}) {
		if d.Override {
			t.Errorf("일정과 같은 값이 예외로 보임: %+v", d)
		}
	}
}

func TestKpassRefund(t *testing.T) {
	sub := commuteSub()
	if got := kpassRefund(sub, 60000, 14); got != 0 {
		t.Errorf("15번 미만인데 환급 %d", got)
	}
	if got := kpassRefund(sub, 60000, 15); got != 12000 {
		t.Errorf("기준금액 아래: %d", got)
	}
	sub.RefundBase = 0
	if got := kpassRefund(sub, 81700, 38); got != 16340 {
		t.Errorf("정액형 없이: %d", got)
	}
}

func TestTransitEstimateFor(t *testing.T) {
	cal := holiday.New(nil)
	sub := commuteSub()
	// 1월 출금 = 12월 이용분
	if fare, refund, _ := transitEstimateFor(sub, nil, "2027-01", cal, nil); fare != 81700 || refund != 19700 {
		t.Errorf("1월 출금: %d %d", fare, refund)
	}
	// 환급 규칙이 없으면 확정한 달의 환급 비율(20%)로
	sub.RefundRateBP, sub.RefundBase = 0, 0
	months := []TransitMonth{{YM: "2026-12", Fare: 70000, Refund: 14000}}
	if fare, refund, basis := transitEstimateFor(sub, months, "2027-01", cal, nil); fare != 81700 || refund != 16340 || basis != 1 {
		t.Errorf("비율로: %d %d %d", fare, refund, basis)
	}
	// 일정이 없으면 지금처럼 확정한 달 평균
	sub.CommuteFare = 0
	if fare, refund, _ := transitEstimateFor(sub, months, "2027-01", cal, nil); fare != 70000 || refund != 14000 {
		t.Errorf("일정 없이: %d %d", fare, refund)
	}
}
