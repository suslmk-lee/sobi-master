package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"sobi/internal/holiday"
)

// ---- 교통카드 출퇴근 일정 ----
//
// 교통카드(K-패스)의 한 달 요금은 출금 달의 전달 1일~말일에 탄 것이다(K뱅크 K-패스 체크카드처럼 전월
// 이용분이 다음 달 정해진 날 빠지는 후불교통). 출퇴근 일정(편도 요금 · 하루 탑승 횟수 · 출근 요일)을 넣으면
// 그 달 출근일(출근 요일 중 공휴일을 빼고 예외일을 반영)을 세어 요금을 어림하고, 환급은 K-패스 규칙으로 어림한다.
//
// 날마다 거래를 만들지는 않는다 — 돈은 한 달에 한 번 빠지고 환급도 달 단위라, 가계부에는 지금처럼 월 실부담
// 한 건만 둔다. 출근일은 거래내역 달력에 표시하고, 그 달력에서 안 나간 날·더 나간 날을 바꾼다.
// 아직 '추정'인 달은 일정·예외일이 바뀌면 다시 어림하고, 실제 금액으로 확정한 달은 건드리지 않는다.

const (
	// kpassMinTrips: K-패스는 한 달에 이만큼 이상 타야 환급한다.
	kpassMinTrips = 15
	// maxCommuteTrips: 하루 탑승 횟수 상한(환승은 한 번으로 친다).
	maxCommuteTrips = 8
)

// normWeekdays 는 출근 요일 문자열을 0~6 숫자만, 중복 없이 오름차순으로 정리한다("4321" → "1234").
func normWeekdays(s string) string {
	var seen [7]bool
	for _, r := range s {
		if r >= '0' && r <= '6' {
			seen[r-'0'] = true
		}
	}
	var b strings.Builder
	for i, ok := range seen {
		if ok {
			b.WriteByte(byte('0' + i))
		}
	}
	return b.String()
}

// hasCommute 는 출퇴근 일정을 쓰는 교통카드인지.
func (s Subscription) hasCommute() bool {
	return s.Kind == KindTransit && s.CommuteFare > 0 && s.CommuteWeekdays != ""
}

// hasRefundRule 은 K-패스 환급 규칙(정률·정액형)을 넣었는지.
func (s Subscription) hasRefundRule() bool { return s.RefundRateBP > 0 || s.RefundBase > 0 }

// commuteDailyFare 는 출근하는 날 하루 요금(편도 요금 × 하루 탑승 횟수).
func (s Subscription) commuteDailyFare() int64 { return s.CommuteFare * int64(s.CommuteTrips) }

// normalizeCommute 는 저장 전에 출퇴근 일정·환급 규칙을 정리한다(normalizeTransit 에서 부른다).
// 한 달 예상 요금(Amount)을 비워 두면 일정으로 보통 달(출근 요일 수 × 52주 ÷ 12) 요금을 넣는다.
func normalizeCommute(sub *Subscription) error {
	if sub.CommuteFare < 0 || sub.RefundBase < 0 {
		return fmt.Errorf("금액은 0원 이상이어야 합니다")
	}
	if sub.RefundRateBP < 0 || sub.RefundRateBP > 10000 {
		return fmt.Errorf("환급률은 0~100%% 사이여야 합니다")
	}
	sub.CommuteWeekdays = normWeekdays(sub.CommuteWeekdays)
	if sub.CommuteTrips <= 0 {
		sub.CommuteTrips = 2
	}
	if sub.CommuteFare == 0 {
		return nil
	}
	if sub.CommuteWeekdays == "" {
		return fmt.Errorf("출근 요일을 고르세요")
	}
	if sub.CommuteTrips > maxCommuteTrips {
		return fmt.Errorf("하루 탑승 횟수는 %d번까지 넣을 수 있습니다", maxCommuteTrips)
	}
	if sub.Amount <= 0 {
		days := int64(len(sub.CommuteWeekdays)*52) / 12
		sub.Amount = days * sub.commuteDailyFare()
	}
	return nil
}

// CommuteDay 는 출퇴근 일정의 하루.
type CommuteDay struct {
	Date      string `json:"date"`
	Commute   bool   `json:"commute"`   // 이 날 출퇴근함(요금이 드는 날)
	Scheduled bool   `json:"scheduled"` // 일정상 출근일(출근 요일이고 공휴일이 아님)
	Override  bool   `json:"override"`  // 사용자가 일정과 다르게 바꾼 날
	Holiday   string `json:"holiday"`   // 출근 요일인데 공휴일이라 빠진 날이면 그 이름
}

// scheduledCommute 는 date 가 일정상 출근일인지와, 출근 요일인데 공휴일이면 그 이름.
func scheduledCommute(sub Subscription, d time.Time, cal *holiday.Calendar) (bool, string) {
	if !strings.ContainsRune(sub.CommuteWeekdays, rune('0'+int(d.Weekday()))) {
		return false, ""
	}
	if cal != nil {
		if h, name := cal.Holiday(d); h {
			return false, name
		}
	}
	return true, ""
}

// commuteMonth 는 ym 달 날마다의 출퇴근 여부. over: 날짜 → 출근 여부(예외일).
func commuteMonth(sub Subscription, ym string, cal *holiday.Calendar, over map[string]bool) []CommuteDay {
	start, err := time.Parse("2006-01", ym)
	if err != nil {
		return nil
	}
	out := []CommuteDay{}
	for d := start; d.Month() == start.Month(); d = d.AddDate(0, 0, 1) {
		key := d.Format(dateLayout)
		sched, hol := scheduledCommute(sub, d, cal)
		day := CommuteDay{Date: key, Commute: sched, Scheduled: sched, Holiday: hol}
		if v, ok := over[key]; ok && v != sched {
			day.Commute, day.Override = v, true
		}
		out = append(out, day)
	}
	return out
}

// kpassRefund 는 한 달 요금 fare · 탑승 trips 의 K-패스 환급 어림.
// 정률(요금 × 환급률)과 정액형(기준금액을 넘는 금액) 중 큰 쪽이고, 15번보다 적게 탄 달은 0이다.
// 정책이 자주 바뀌어 환급률·기준금액은 사용자가 넣은 값을 쓴다.
func kpassRefund(sub Subscription, fare int64, trips int) int64 {
	if trips < kpassMinTrips || fare <= 0 {
		return 0
	}
	rate := fare * int64(sub.RefundRateBP) / 10000
	var fixed int64
	if sub.RefundBase > 0 && fare > sub.RefundBase {
		fixed = fare - sub.RefundBase
	}
	if fixed > rate {
		return fixed
	}
	return rate
}

// CommuteUsage 는 한 달(이용 달) 출퇴근 합계.
type CommuteUsage struct {
	YM         string `json:"ym"`         // 이용 달
	ChargeDate string `json:"chargeDate"` // 이 달 이용분이 빠지는 날(다음 달 출금일)
	Days       int    `json:"days"`       // 출근일
	DaysSoFar  int    `json:"daysSoFar"`  // 오늘까지 지난 출근일(오늘 포함)
	Trips      int    `json:"trips"`
	Fare       int64  `json:"fare"`
	Refund     int64  `json:"refund"` // 환급 규칙이 없으면 0
}

func commuteUsage(sub Subscription, ym string, cal *holiday.Calendar, over map[string]bool, today string) CommuteUsage {
	u := CommuteUsage{YM: ym}
	for _, d := range commuteMonth(sub, ym, cal, over) {
		if !d.Commute {
			continue
		}
		u.Days++
		if d.Date <= today {
			u.DaysSoFar++
		}
	}
	u.Trips = u.Days * sub.CommuteTrips
	u.Fare = int64(u.Days) * sub.commuteDailyFare()
	if sub.hasRefundRule() {
		u.Refund = kpassRefund(sub, u.Fare, u.Trips)
	}
	if cal != nil {
		u.ChargeDate, _ = transitDate(sub, addYM(ym, 1), cal)
	}
	return u
}

// transitEstimateFor 는 ym 달 출금의 어림값.
//   - 출퇴근 일정이 있으면: 요금 = 전달(이용 달) 출근일 × 하루 요금.
//   - 없으면: 지금처럼 확정한 최근 달 평균(TransitEstimate).
//   - 환급: 환급 규칙이 있으면 K-패스 규칙, 없으면 확정한 달들의 환급 비율, 그것도 없으면 0.
func transitEstimateFor(sub Subscription, months []TransitMonth, ym string, cal *holiday.Calendar, over map[string]bool) (fare, refund int64, basis int) {
	avgFare, avgRefund, basis := TransitEstimate(sub, months)
	if !sub.hasCommute() {
		if sub.hasRefundRule() {
			return avgFare, kpassRefund(sub, avgFare, kpassMinTrips), basis
		}
		return avgFare, avgRefund, basis
	}
	u := commuteUsage(sub, addYM(ym, -1), cal, over, "")
	fare = u.Fare
	switch {
	case sub.hasRefundRule():
		refund = u.Refund
	case basis > 0 && avgFare > 0:
		refund = (fare*avgRefund + avgFare/2) / avgFare
	}
	return fare, refund, basis
}

// commuteOverrides 는 교통카드 subID 의 예외일 전체(날짜 → 출근 여부).
func (s *Store) commuteOverrides(subID int64) (map[string]bool, error) {
	rows, err := s.query(`SELECT date, commute FROM transit_commute_days WHERE subscription_id=?`, subID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var d string
		var c int
		if err := rows.Scan(&d, &c); err != nil {
			return nil, err
		}
		out[d] = c == 1
	}
	return out, rows.Err()
}

// SetCommuteDay 는 교통카드 subID 의 date 하루 출퇴근을 바꾼다. state: "on"(출근함) | "off"(안 함) | "auto"(일정대로).
// 일정과 같은 값이면 예외를 지운다 — 예외일 표에는 일정과 다른 날만 남는다.
// 바꾼 뒤 아직 추정인 달을 다시 어림하는 일은 RunTransit 이 한다.
func (s *Store) SetCommuteDay(subID int64, date, state string) error {
	d, err := time.Parse(dateLayout, date)
	if err != nil {
		return fmt.Errorf("날짜가 올바르지 않습니다")
	}
	sub, err := s.GetSubscription(subID)
	if err != nil {
		return err
	}
	if !sub.hasCommute() {
		return fmt.Errorf("출퇴근 일정이 없는 교통카드입니다")
	}
	cal, err := s.Calendar()
	if err != nil {
		return err
	}
	sched, _ := scheduledCommute(sub, d, cal)
	var want bool
	switch state {
	case "on":
		want = true
	case "off":
		want = false
	case "auto":
		want = sched
	default:
		return fmt.Errorf("알 수 없는 값: %s", state)
	}
	if want == sched {
		_, err = s.exec(`DELETE FROM transit_commute_days WHERE subscription_id=? AND date=?`, subID, date)
		return err
	}
	_, err = s.exec(`
INSERT INTO transit_commute_days(subscription_id, date, commute) VALUES(?,?,?)
ON CONFLICT (subscription_id, date) DO UPDATE SET commute=EXCLUDED.commute`, subID, date, boolToInt(want))
	return err
}

// CommuteCal 은 거래내역 달력에 그릴 교통카드 한 장의 한 달 출퇴근.
type CommuteCal struct {
	SubID     int64        `json:"subId"`
	Name      string       `json:"name"`
	DailyFare int64        `json:"dailyFare"` // 출근하는 날 하루 요금
	Days      []CommuteDay `json:"days"`
	Usage     CommuteUsage `json:"usage"`
	// Confirmed 면 이 달 이용분이 들어간 출금을 이미 실제 금액으로 확정했다 — 날짜를 바꿔도 금액은 그대로다.
	Confirmed bool `json:"confirmed"`
}

// CommuteCalendar 는 ym 달, 출퇴근 일정이 있는 켜진 교통카드마다의 출퇴근 날짜.
func (s *Store) CommuteCalendar(ym string, today time.Time) ([]CommuteCal, error) {
	out := []CommuteCal{}
	if !validYM(ym) {
		return out, fmt.Errorf("어느 달인지 고르세요")
	}
	subs, err := s.ListSubscriptions()
	if err != nil {
		return out, err
	}
	var cal *holiday.Calendar
	for _, sub := range subs {
		if !sub.Active || !sub.hasCommute() {
			continue
		}
		if cal == nil {
			if cal, err = s.Calendar(); err != nil {
				return out, err
			}
		}
		over, err := s.commuteOverrides(sub.ID)
		if err != nil {
			return out, err
		}
		months, err := s.TransitMonths(sub.ID)
		if err != nil {
			return out, err
		}
		c := CommuteCal{
			SubID: sub.ID, Name: sub.Name, DailyFare: sub.commuteDailyFare(),
			Days:  commuteMonth(sub, ym, cal, over),
			Usage: commuteUsage(sub, ym, cal, over, today.Format(dateLayout)),
		}
		charge := addYM(ym, 1)
		for _, m := range months {
			if m.YM == charge && !m.Estimated {
				c.Confirmed = true
			}
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
