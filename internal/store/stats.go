package store

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"
)

// Series 는 라벨 1개에 대한 숫자 시계열(일별·월별 공용).
// Values 의 의미(일/월)는 호출 맥락(DailyByDimension/CategoryTrend)이 정한다.
type Series struct {
	Name   string  `json:"name"`
	Color  string  `json:"color"` // 지정 색(없으면 빈 문자열 → 프론트가 팔레트로 대체)
	Total  int64   `json:"total"`
	Values []int64 `json:"values"`
}

// topNSeries 는 합계 내림차순으로 정렬된 series 에서 상위 n개만 남기고
// 나머지를 "기타" 한 줄로 합친다. length 는 각 Values 의 길이.
func topNSeries(series []Series, n, length int) []Series {
	if len(series) <= n {
		return series
	}
	rest := Series{Name: "기타", Values: make([]int64, length)}
	for _, s := range series[n:] {
		rest.Total += s.Total
		for i := range s.Values {
			rest.Values[i] += s.Values[i]
		}
	}
	out := make([]Series, 0, n+1)
	out = append(out, series[:n]...)
	out = append(out, rest)
	return out
}

// DailyByDimension 은 통계 탭의 멀티라인 일별 차트용 응답.
// 각 Series 의 Values 길이는 Days (index 0 = 1일).
type DailyByDimension struct {
	Days   int      `json:"days"`
	Series []Series `json:"series"`
}

// DailyByDimension 은 해당 월의 일별 지출을 차원별로 분해해 돌려준다.
// dimension: paymentMethod | member | category(주 기준) | categorySub(부 기준).
// 상위 7개 + 기타로 묶는다.
func (s *Store) DailyByDimension(year, month int, dimension string) (DailyByDimension, error) {
	days := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	out := DailyByDimension{Days: days, Series: []Series{}}

	var nameExpr, colorExpr, join string
	switch dimension {
	case "member":
		nameExpr = nameMember
		colorExpr = "''"
		join = joinMember
	case "category":
		nameExpr = catNameExpr(CatLevelMain)
		colorExpr = "''"
		join = joinCategory
	case "categorySub":
		nameExpr = catNameExpr(CatLevelSub)
		colorExpr = "''"
		join = joinCategory
	default: // paymentMethod
		nameExpr = namePayment
		colorExpr = "COALESCE(pm.color, '')"
		join = joinPayment
	}

	prefix := fmt.Sprintf("%04d-%02d", year, month) + "%"
	// nameExpr/colorExpr/join 은 위 switch 의 고정 문자열뿐이라 주입 위험 없음.
	q := fmt.Sprintf(`
SELECT %s AS name, %s AS color, CAST(substr(t.date,9,2) AS INTEGER) AS day, SUM(t.amount)
FROM transactions t %s
WHERE t.date LIKE ? AND t.direction='expense'
GROUP BY 1, 2, 3`, nameExpr, colorExpr, join)

	rows, err := s.query(q, prefix)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	type acc struct {
		color string
		total int64
		daily []int64
	}
	byName := map[string]*acc{}
	for rows.Next() {
		var name, color string
		var day int
		var amt int64
		if err := rows.Scan(&name, &color, &day, &amt); err != nil {
			return out, err
		}
		a := byName[name]
		if a == nil {
			a = &acc{daily: make([]int64, days)}
			byName[name] = a
		}
		if a.color == "" && color != "" {
			a.color = color
		}
		if day >= 1 && day <= days {
			a.daily[day-1] += amt
		}
		a.total += amt
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	series := make([]Series, 0, len(byName))
	for name, a := range byName {
		series = append(series, Series{Name: name, Color: a.color, Total: a.total, Values: a.daily})
	}
	sort.Slice(series, func(i, j int) bool {
		if series[i].Total != series[j].Total {
			return series[i].Total > series[j].Total
		}
		return series[i].Name < series[j].Name
	})
	out.Series = topNSeries(series, 7, days)
	return out, nil
}

// YearSummary 는 한 해의 월별 추이 + 연 합계 + 전년 대비 + 카테고리별 지출.
type YearSummary struct {
	Year          int           `json:"year"`
	Months        []MonthPoint  `json:"months"` // 1월~12월
	TotalIncome   int64         `json:"totalIncome"`
	TotalExpense  int64         `json:"totalExpense"`
	TotalTransfer int64         `json:"totalTransfer"`
	PrevIncome    int64         `json:"prevIncome"`
	PrevExpense   int64         `json:"prevExpense"`
	PrevTransfer  int64         `json:"prevTransfer"`
	ByCategory    []NamedAmount `json:"byCategory"` // 연간 지출 카테고리별(내림차순)
}

// yearTotals 는 한 해의 수입/지출/이체 합계.
func (s *Store) yearTotals(year int) (inc, exp, tr int64, err error) {
	prefix := fmt.Sprintf("%04d", year) + "-%"
	err = s.queryRow(`
SELECT
	COALESCE(SUM(CASE WHEN direction='income'   THEN amount END), 0),
	COALESCE(SUM(CASE WHEN direction='expense'  THEN amount END), 0),
	COALESCE(SUM(CASE WHEN direction='transfer' THEN amount END), 0)
FROM transactions WHERE date LIKE ?`, prefix).Scan(&inc, &exp, &tr)
	return
}

// YearSummary 는 연간 보기용 집계.
func (s *Store) YearSummary(year int) (YearSummary, error) {
	out := YearSummary{Year: year, Months: make([]MonthPoint, 12), ByCategory: []NamedAmount{}}
	for i := 0; i < 12; i++ {
		out.Months[i] = MonthPoint{Month: fmt.Sprintf("%04d-%02d", year, i+1)}
	}

	prefix := fmt.Sprintf("%04d", year) + "-%"
	rows, err := s.query(`
SELECT CAST(substr(date,6,2) AS INTEGER), direction, SUM(amount)
FROM transactions WHERE date LIKE ? GROUP BY 1, 2`, prefix)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var mo int
		var dir string
		var amt int64
		if err := rows.Scan(&mo, &dir, &amt); err != nil {
			return out, err
		}
		if mo < 1 || mo > 12 {
			continue
		}
		switch dir {
		case "income":
			out.Months[mo-1].Income = amt
			out.TotalIncome += amt
		case "expense":
			out.Months[mo-1].Expense = amt
			out.TotalExpense += amt
		case "transfer":
			out.Months[mo-1].Transfer = amt
			out.TotalTransfer += amt
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	pi, pe, pt, err := s.yearTotals(year - 1)
	if err != nil {
		return out, err
	}
	out.PrevIncome, out.PrevExpense, out.PrevTransfer = pi, pe, pt

	// 연간 카테고리 집계는 주 기준으로 합산한다
	crows, err := s.query(`
SELECT `+nameCategory+`, SUM(t.amount)
FROM transactions t `+joinCategory+`
WHERE t.date LIKE ? AND t.direction='expense'
GROUP BY 1 ORDER BY SUM(t.amount) DESC`, prefix)
	if err != nil {
		return out, err
	}
	defer crows.Close()
	for crows.Next() {
		var na NamedAmount
		na.Kind = "expense"
		if err := crows.Scan(&na.Name, &na.Amount); err != nil {
			return out, err
		}
		out.ByCategory = append(out.ByCategory, na)
	}
	return out, crows.Err()
}

// CardCategory 는 결제수단 한 개의 카테고리별 지출 구성(적층 막대용).
type CardCategory struct {
	Card       string        `json:"card"`
	Color      string        `json:"color"`
	Total      int64         `json:"total"`
	Categories []NamedAmount `json:"categories"` // 금액 내림차순
}

// groupBreakdown 은 해당 월의 지출을 그룹 차원(gName/gColor/gJoin)별로 묶고,
// 각 그룹 안을 세그먼트 차원(segName/segJoin)으로 나눠 집계한다.
// 그룹은 총액 내림차순, 각 세그먼트도 금액 내림차순. 표현식은 호출부의 고정 문자열뿐이라 주입 위험 없음.
func (s *Store) groupBreakdown(year, month int, gName, gColor, gJoin, segName, segJoin string) ([]CardCategory, error) {
	prefix := fmt.Sprintf("%04d-%02d", year, month) + "%"
	q := fmt.Sprintf(`
SELECT %s, %s, %s, SUM(t.amount)
FROM transactions t
%s
%s
WHERE t.date LIKE ? AND t.direction='expense'
GROUP BY 1, 2, 3`, gName, gColor, segName, gJoin, segJoin)
	rows, err := s.query(q, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type acc struct {
		color string
		total int64
		segs  []NamedAmount
	}
	order := []string{}
	byGroup := map[string]*acc{}
	for rows.Next() {
		var name, color, seg string
		var amt int64
		if err := rows.Scan(&name, &color, &seg, &amt); err != nil {
			return nil, err
		}
		a := byGroup[name]
		if a == nil {
			a = &acc{color: color}
			byGroup[name] = a
			order = append(order, name)
		}
		if a.color == "" && color != "" {
			a.color = color
		}
		a.total += amt
		a.segs = append(a.segs, NamedAmount{Name: seg, Kind: "expense", Amount: amt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]CardCategory, 0, len(byGroup))
	for _, name := range order {
		a := byGroup[name]
		sort.Slice(a.segs, func(i, j int) bool {
			if a.segs[i].Amount != a.segs[j].Amount {
				return a.segs[i].Amount > a.segs[j].Amount
			}
			return a.segs[i].Name < a.segs[j].Name
		})
		out = append(out, CardCategory{Card: name, Color: a.color, Total: a.total, Categories: a.segs})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Card < out[j].Card
	})
	return out, nil
}

const (
	// 카테고리는 주/부 2단이라 상위(cp)까지 조인해야 주 기준 롤업이 가능하다.
	joinCategory = `LEFT JOIN categories c ON c.id = t.category_id
LEFT JOIN categories cp ON cp.id = c.parent_id`
	joinMember  = "LEFT JOIN members m ON m.id = t.member_id"
	joinPayment = "LEFT JOIN payment_methods pm ON pm.id = t.payment_method_id"
	// nameCategory 는 주 기준(부는 주로 합산). 부 기준은 catNameExpr(CatLevelSub) 사용.
	nameCategory = "COALESCE(cp.name, c.name, '(미분류)')"
	nameMember   = "COALESCE(m.name,'(미지정)')"
	namePayment  = "COALESCE(pm.name,'(미지정)')"
)

// 카테고리 집계 기준.
const (
	CatLevelMain = "main" // 주 기준: 부 지출을 주로 합산
	CatLevelSub  = "sub"  // 부 기준: 말단 그대로, "주 > 부" 전체 경로로 표시
)

// catNameExpr 는 집계 기준(level)에 맞는 카테고리 이름 표현식을 돌려준다.
// joinCategory 로 c(카테고리)·cp(상위) 가 조인돼 있어야 한다.
func catNameExpr(level string) string {
	if level == CatLevelSub {
		return `CASE WHEN c.id IS NULL THEN '(미분류)'
                WHEN cp.name IS NULL THEN c.name
                ELSE cp.name || ' > ' || c.name END`
	}
	return nameCategory
}

// CardCategoryBreakdown 은 해당 월의 지출을 결제수단별 카테고리 구성으로 집계한다.
func (s *Store) CardCategoryBreakdown(year, month int) ([]CardCategory, error) {
	return s.groupBreakdown(year, month, namePayment, "COALESCE(pm.color,'')", joinPayment, nameCategory, joinCategory)
}

// MemberCategoryBreakdown 은 해당 월의 지출을 귀속자별 카테고리 구성으로 집계한다.
func (s *Store) MemberCategoryBreakdown(year, month int) ([]CardCategory, error) {
	return s.groupBreakdown(year, month, nameMember, "''", joinMember, nameCategory, joinCategory)
}

// CategoryMemberBreakdown 은 해당 월의 지출을 카테고리별 귀속자 구성으로 집계한다.
// level: main(주 기준 합산) | sub(부 기준).
func (s *Store) CategoryMemberBreakdown(year, month int, level string) ([]CardCategory, error) {
	return s.groupBreakdown(year, month, catNameExpr(level), "''", joinCategory, nameMember, joinMember)
}

// CardPace 는 카드 한 장의 현재 실적기간 누적 사용 추이(목표 대비 페이스).
type CardPace struct {
	Card        PaymentMethod `json:"card"`
	PeriodStart string        `json:"periodStart"`
	PeriodEnd   string        `json:"periodEnd"`
	Target      int64         `json:"target"`
	Days        int           `json:"days"`       // 실적기간 총 일수
	Elapsed     int           `json:"elapsed"`    // 시작일~오늘 경과 일수(1-based, 기간 종료 후엔 Days)
	Spent       int64         `json:"spent"`      // 현재까지 누적
	Projected   int64         `json:"projected"`  // 현재 페이스 기준 기간말 예상액
	Achieved    bool          `json:"achieved"`   // 현재 누적이 이미 목표 충족
	OnTrack     bool          `json:"onTrack"`    // 예상액이 목표 이상(달성 페이스)
	Cumulative  []int64       `json:"cumulative"` // 1일차~경과일 일별 누적(length = Elapsed)
}

// dailyInRange 는 결제수단 한 개의 [start, end] 기간 내 일별 지출을
// 기간 시작일 기준 오프셋 배열(index 0 = start 당일)로 돌려준다.
func (s *Store) dailyInRange(pmID int64, start, end time.Time) ([]int64, error) {
	days := int(end.Sub(start).Hours()/24) + 1
	if days < 1 {
		days = 1
	}
	daily := make([]int64, days)
	rows, err := s.query(`
SELECT date, SUM(amount) FROM transactions
WHERE payment_method_id=? AND direction='expense' AND exclude_perf = 0
  AND date >= ? AND date <= ?
GROUP BY date`, pmID, start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var dstr string
		var amt int64
		if err := rows.Scan(&dstr, &amt); err != nil {
			return nil, err
		}
		d, perr := time.ParseInLocation("2006-01-02", dstr, start.Location())
		if perr != nil {
			continue
		}
		off := int(d.Sub(start).Hours() / 24)
		if off >= 0 && off < days {
			daily[off] += amt
		}
	}
	return daily, rows.Err()
}

// CardPaces 는 실적 목표(perf_target>0)가 설정된 카드 각각의 현재 실적기간
// 누적 사용 추이와 목표 대비 페이스를 돌려준다.
func (s *Store) CardPaces(today time.Time) ([]CardPace, error) {
	pms, err := s.ListPaymentMethods()
	if err != nil {
		return nil, err
	}
	out := []CardPace{}
	for _, pm := range pms {
		if pm.Type != "card" || pm.PerfTarget <= 0 || pm.IsClosed(today.Format(dateLayout)) {
			continue
		}
		start, end := perfPeriod(today, pm.CycleStartDay)
		daily, err := s.dailyInRange(pm.ID, start, end)
		if err != nil {
			return nil, err
		}
		days := len(daily)
		elapsed := int(today.Sub(start).Hours()/24) + 1
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed > days {
			elapsed = days
		}

		cum := make([]int64, elapsed)
		var run int64
		for i := 0; i < elapsed; i++ {
			run += daily[i]
			cum[i] = run
		}
		var projected int64
		if elapsed > 0 {
			projected = run * int64(days) / int64(elapsed)
		}
		out = append(out, CardPace{
			Card:        pm,
			PeriodStart: start.Format("2006-01-02"),
			PeriodEnd:   end.Format("2006-01-02"),
			Target:      pm.PerfTarget,
			Days:        days,
			Elapsed:     elapsed,
			Spent:       run,
			Projected:   projected,
			Achieved:    run >= pm.PerfTarget,
			OnTrack:     projected >= pm.PerfTarget,
			Cumulative:  cum,
		})
	}
	return out, nil
}

// CumCompare 는 이번 달과 전월의 일별 누적 지출 비교.
type CumCompare struct {
	Days       int     `json:"days"`       // 비교 x축 길이 = max(이번달 말일, 전월 말일)
	CompareDay int     `json:"compareDay"` // 동일시점 기준일(현재 달이면 오늘, 아니면 말일)
	CurMonth   string  `json:"curMonth"`   // YYYY-MM
	PrevMonth  string  `json:"prevMonth"`
	Current    []int64 `json:"current"`  // 이번 달 일별 누적(length Days, 말일 이후 마지막값 유지)
	Previous   []int64 `json:"previous"` // 전월 일별 누적(length Days)
}

// cumulativeFill 은 일별 금액을 누적으로 바꾸고, points 길이를 넘는 날은 마지막 누적값을 유지한다.
func cumulativeFill(points []DayPoint, length int) []int64 {
	out := make([]int64, length)
	var run int64
	for i := 0; i < length; i++ {
		if i < len(points) {
			run += points[i].Amount
		}
		out[i] = run
	}
	return out
}

// CumulativeCompare 는 (year, month) 와 그 전월의 일별 누적 지출을 같은 길이로 맞춰 돌려준다.
func (s *Store) CumulativeCompare(year, month int, today time.Time) (CumCompare, error) {
	cur, err := s.DailyExpenses(year, month)
	if err != nil {
		return CumCompare{}, err
	}
	py, pm := year, month-1
	if pm == 0 {
		py, pm = year-1, 12
	}
	prev, err := s.DailyExpenses(py, pm)
	if err != nil {
		return CumCompare{}, err
	}

	curLast, prevLast := len(cur), len(prev)
	days := curLast
	if prevLast > days {
		days = prevLast
	}

	compareDay := curLast
	if year == today.Year() && month == int(today.Month()) {
		if today.Day() < compareDay {
			compareDay = today.Day()
		}
	}

	return CumCompare{
		Days:       days,
		CompareDay: compareDay,
		CurMonth:   fmt.Sprintf("%04d-%02d", year, month),
		PrevMonth:  fmt.Sprintf("%04d-%02d", py, pm),
		Current:    cumulativeFill(cur, days),
		Previous:   cumulativeFill(prev, days),
	}, nil
}

// WeekdayAvg 는 요일별 평균 지출. Avg 는 그 요일이 해당 월에 등장한 날 수(Count)로 나눈 값.
type WeekdayAvg struct {
	Weekday int   `json:"weekday"` // 0=일 ... 6=토
	Total   int64 `json:"total"`
	Count   int   `json:"count"`
	Avg     int64 `json:"avg"`
}

// WeekdayAverages 는 해당 월의 요일별 평균 지출을 돌려준다(일~토 7칸 고정).
func (s *Store) WeekdayAverages(year, month int) ([]WeekdayAvg, error) {
	out := make([]WeekdayAvg, 7)
	for i := range out {
		out[i].Weekday = i
	}

	first := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	lastDay := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	for d := 0; d < lastDay; d++ {
		wd := int(first.AddDate(0, 0, d).Weekday())
		out[wd].Count++
	}

	prefix := fmt.Sprintf("%04d-%02d", year, month) + "%"
	rows, err := s.query(`
SELECT EXTRACT(DOW FROM date::date)::int AS dow, SUM(amount)
FROM transactions
WHERE date LIKE ? AND direction='expense'
GROUP BY 1`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var dow int
		var amt int64
		if err := rows.Scan(&dow, &amt); err != nil {
			return nil, err
		}
		if dow >= 0 && dow <= 6 {
			out[dow].Total = amt
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Count > 0 {
			out[i].Avg = out[i].Total / int64(out[i].Count)
		}
	}
	return out, nil
}

// CategoryTrend 는 (year, month)를 마지막으로 하는 최근 n개월의 카테고리별 월별 지출 추이.
type CategoryTrend struct {
	Months []string `json:"months"` // ["2026-01", ...] 오래된→최신
	Series []Series `json:"series"` // 상위 카테고리, 각 Values 길이 = len(Months)
}

// seriesTrend 는 최근 n개월의 한 차원(nameExpr/join)별 월별 지출 추이를 돌려준다.
// topN>0 이면 상위 topN + "기타"로 묶고, 0이면 전체 시리즈를 총액순으로 돌려준다.
func (s *Store) seriesTrend(year, month, n int, nameExpr, join string, topN int) (CategoryTrend, error) {
	return s.seriesTrendWhere(year, month, n, nameExpr, join, topN, "", nil)
}

// seriesTrendWhere 는 seriesTrend 에 추가 조건절을 붙인 것. 카테고리 하나로 좁힐 때 쓴다.
// extraWhere 는 "AND ..." 없이 조건만 넘기고, 그 안의 ? 개수만큼 extraArgs 를 준다.
func (s *Store) seriesTrendWhere(year, month, n int, nameExpr, join string, topN int,
	extraWhere string, extraArgs []interface{}) (CategoryTrend, error) {
	if n < 1 {
		n = 6
	}
	months := make([]string, n)
	idx := map[string]int{}
	t := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	for i := n - 1; i >= 0; i-- {
		key := t.Format("2006-01")
		months[i] = key
		idx[key] = i
		t = t.AddDate(0, -1, 0)
	}
	out := CategoryTrend{Months: months, Series: []Series{}}
	first, last := months[0], months[n-1]

	cond := ""
	if extraWhere != "" {
		cond = " AND " + extraWhere
	}
	q := fmt.Sprintf(`
SELECT %s AS name, substr(t.date,1,7) AS ym, SUM(t.amount)
FROM transactions t %s
WHERE substr(t.date,1,7) >= ? AND substr(t.date,1,7) <= ? AND t.direction='expense'%s
GROUP BY 1, 2`, nameExpr, join, cond)
	rows, err := s.query(q, append([]interface{}{first, last}, extraArgs...)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	type acc struct {
		total   int64
		monthly []int64
	}
	byName := map[string]*acc{}
	for rows.Next() {
		var name, ym string
		var amt int64
		if err := rows.Scan(&name, &ym, &amt); err != nil {
			return out, err
		}
		a := byName[name]
		if a == nil {
			a = &acc{monthly: make([]int64, n)}
			byName[name] = a
		}
		if i, ok := idx[ym]; ok {
			a.monthly[i] += amt
			a.total += amt
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	series := make([]Series, 0, len(byName))
	for name, a := range byName {
		series = append(series, Series{Name: name, Total: a.total, Values: a.monthly})
	}
	sort.Slice(series, func(i, j int) bool {
		if series[i].Total != series[j].Total {
			return series[i].Total > series[j].Total
		}
		return series[i].Name < series[j].Name
	})
	if topN > 0 {
		out.Series = topNSeries(series, topN, n)
	} else {
		out.Series = series
	}
	return out, nil
}

// CategoryTrend 는 상위 6개 카테고리 + 기타의 최근 n개월 월별 지출 추이.
// level: main(주 기준 합산) | sub(부 기준).
func (s *Store) CategoryTrend(year, month, n int, level string) (CategoryTrend, error) {
	return s.seriesTrend(year, month, n, catNameExpr(level), joinCategory, 6)
}

// MemberTrend 는 귀속자별 최근 n개월 월별 지출 추이.
func (s *Store) MemberTrend(year, month, n int) (CategoryTrend, error) {
	return s.seriesTrend(year, month, n, nameMember, joinMember, 6)
}

// CategoryMatrix 는 히트맵용: 전체 카테고리(묶음 없음)의 최근 n개월 월별 지출 추이.
// level: main(주 기준 합산) | sub(부 기준).
func (s *Store) CategoryMatrix(year, month, n int, level string) (CategoryTrend, error) {
	return s.seriesTrend(year, month, n, catNameExpr(level), joinCategory, 0)
}

// CategoryDelta 는 카테고리 하나의 전월 대비 지출 변화.
type CategoryDelta struct {
	Name    string `json:"name"`
	Current int64  `json:"current"`
	Prev    int64  `json:"prev"`
	Delta   int64  `json:"delta"` // Current - Prev
	Pct     int    `json:"pct"`   // 전월 대비 증감률(%). Prev=0 이면 0 — IsNew 로 구분한다
	IsNew   bool   `json:"isNew"` // 전월엔 없던 지출
	Gone    bool   `json:"gone"`  // 이번 달엔 사라진 지출
}

// CategoryCompare 는 이번 달과 전월의 카테고리별 지출 비교.
type CategoryCompare struct {
	Month     string          `json:"month"`     // "YYYY-MM"
	PrevMonth string          `json:"prevMonth"` //
	Total     int64           `json:"total"`
	PrevTotal int64           `json:"prevTotal"`
	Rows      []CategoryDelta `json:"rows"` // 증감액 절댓값 내림차순
}

// CategoryCompare 는 카테고리별로 이번 달과 전월 지출을 나란히 놓고 증감을 돌려준다.
// 총지출이 늘어도 어느 카테고리가 끌어올렸는지는 총액만으로는 알 수 없으므로,
// 금액순이 아니라 "증감액이 큰 순"으로 정렬해 원인이 위로 오게 한다.
// 한쪽 달에만 있는 카테고리도 신규/사라짐으로 함께 싣는다. level 은 main|sub.
func (s *Store) CategoryCompare(year, month int, level string) (CategoryCompare, error) {
	cur := fmt.Sprintf("%04d-%02d", year, month)
	py, pm := prevMonthOf(year, month)
	prev := fmt.Sprintf("%04d-%02d", py, pm)
	out := CategoryCompare{Month: cur, PrevMonth: prev, Rows: []CategoryDelta{}}

	q := fmt.Sprintf(`
SELECT %s AS name,
       COALESCE(SUM(t.amount) FILTER (WHERE substr(t.date,1,7) = ?), 0),
       COALESCE(SUM(t.amount) FILTER (WHERE substr(t.date,1,7) = ?), 0)
FROM transactions t %s
WHERE t.direction='expense' AND substr(t.date,1,7) IN (?, ?)
GROUP BY 1`, catNameExpr(level), joinCategory)
	rows, err := s.query(q, cur, prev, cur, prev)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var d CategoryDelta
		if err := rows.Scan(&d.Name, &d.Current, &d.Prev); err != nil {
			return out, err
		}
		d.Delta = d.Current - d.Prev
		switch {
		case d.Prev == 0:
			d.IsNew = true
		case d.Current == 0:
			d.Gone = true
			d.Pct = -100
		default:
			d.Pct = int(d.Delta * 100 / d.Prev)
		}
		out.Total += d.Current
		out.PrevTotal += d.Prev
		out.Rows = append(out.Rows, d)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i].Delta, out.Rows[j].Delta
		if a < 0 {
			a = -a
		}
		if b < 0 {
			b = -b
		}
		if a != b {
			return a > b
		}
		return out.Rows[i].Current > out.Rows[j].Current
	})
	return out, nil
}

// 카테고리 월별 상세에서 쪼갤 수 있는 기준.
const (
	BreakSub      = "sub"      // 부 카테고리 (주를 골랐을 때만 의미 있음)
	BreakMerchant = "merchant" // 가맹점
	BreakMember   = "member"   // 귀속자
	BreakPayment  = "payment"  // 결제수단
)

// CategoryMonthly 는 카테고리 하나를 골라 "월 × 항목"으로 쪼갠 표를 돌려준다.
// 카테고리별 추이는 달마다 총액만 보여 주는데, 그 달에 왜 늘었는지는 항목을 쪼개야 보인다.
// 주 카테고리를 고르면 하위 부 지출까지 포함한다. by 는 sub|merchant|member|payment.
func (s *Store) CategoryMonthly(year, month, n int, categoryID int64, by string) (CategoryTrend, error) {
	join := ""
	switch by {
	case BreakMember:
		join = joinMember
	case BreakPayment:
		join = joinPayment
	case BreakMerchant:
	default:
		join = joinCategory
	}
	return s.seriesTrendWhere(year, month, n, breakNameExpr(by, "pm"), join, 0,
		catScopeT, []interface{}{categoryID, categoryID})
}

// breakNameExpr 는 월 × 항목 표에서 항목 이름을 만드는 식.
// 집계와 드릴다운이 같은 식을 써야 칸 금액과 거래 목록 합계가 어긋나지 않는다.
// pmAlias 는 payment_methods 조인 별칭(집계 쪽은 pm, 거래 목록 쪽은 p).
func breakNameExpr(by, pmAlias string) string {
	switch by {
	case BreakMerchant:
		return `CASE WHEN TRIM(t.merchant) = '' THEN '(가맹점 없음)' ELSE TRIM(t.merchant) END`
	case BreakMember:
		return nameMember
	case BreakPayment:
		return `COALESCE(` + pmAlias + `.name,'(미지정)')`
	default: // sub — 주에 바로 단 지출과 부에 단 지출을 구분해야 "어디로 샜는지"가 보인다
		return `CASE WHEN c.id IS NULL THEN '(미분류)'
                WHEN c.parent_id IS NULL THEN c.name || ' (주 직접)'
                ELSE c.name END`
	}
}

// MatrixCellTx 는 카테고리 × 월 히트맵의 칸 하나에 해당하는 거래 목록.
// 행 이름이 카테고리 id 가 아니라 표시 이름이므로, 집계와 같은 이름 식(catNameExpr)으로 되짚는다.
func (s *Store) MatrixCellTx(ym, name, level string) ([]Transaction, error) {
	q := txSelect + `WHERE t.direction='expense'
AND substr(t.date,1,7) = ? AND ` + catNameExpr(level) + ` = ?
ORDER BY t.date, t.id`
	return s.scanTxList(q, ym, name)
}

// CategoryMonthlyTx 는 월 × 항목 표의 칸 하나(ym, 항목 key)에 해당하는 거래 목록.
// 표에서 칸을 눌러 "이 달 이 항목에 뭐가 들었나"를 열어 볼 때 쓴다.
func (s *Store) CategoryMonthlyTx(ym string, categoryID int64, by, key string) ([]Transaction, error) {
	q := txSelect + `WHERE ` + catScopeT + ` AND t.direction='expense'
AND substr(t.date,1,7) = ? AND ` + breakNameExpr(by, "p") + ` = ?
ORDER BY t.date, t.id`
	return s.scanTxList(q, categoryID, categoryID, ym, key)
}

// scanTxList 는 txSelect 기반 질의를 거래 목록으로 읽는다.
func (s *Store) scanTxList(query string, args ...interface{}) ([]Transaction, error) {
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Transaction{}
	for rows.Next() {
		t, err := s.scanTx(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MemberStat 은 귀속자 한 명의 해당 월 지출 요약.
type MemberStat struct {
	Member            string `json:"member"`
	Total             int64  `json:"total"`
	Prev              int64  `json:"prev"`  // 전월 지출
	Share             int    `json:"share"` // 이번 달 총지출 대비 비중(%)
	TopCategory       string `json:"topCategory"`
	TopCategoryAmount int64  `json:"topCategoryAmount"`
	TopMerchant       string `json:"topMerchant"`
	TopMerchantAmount int64  `json:"topMerchantAmount"`
}

// memberTotals 는 해당 월 귀속자별 지출 합계 맵.
func (s *Store) memberTotals(year, month int) (map[string]int64, error) {
	prefix := fmt.Sprintf("%04d-%02d", year, month) + "%"
	rows, err := s.query(`
SELECT COALESCE(m.name,'(미지정)'), SUM(t.amount)
FROM transactions t LEFT JOIN members m ON m.id = t.member_id
WHERE t.date LIKE ? AND t.direction='expense'
GROUP BY 1`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var amt int64
		if err := rows.Scan(&name, &amt); err != nil {
			return nil, err
		}
		out[name] = amt
	}
	return out, rows.Err()
}

// MemberStats 는 귀속자별 지출 요약(총액·비중·전월 대비·최다 카테고리/가맹점)을 총액순으로 돌려준다.
func (s *Store) MemberStats(year, month int) ([]MemberStat, error) {
	mcb, err := s.MemberCategoryBreakdown(year, month)
	if err != nil {
		return nil, err
	}
	py, pm := year, month-1
	if pm == 0 {
		py, pm = year-1, 12
	}
	prev, err := s.memberTotals(py, pm)
	if err != nil {
		return nil, err
	}

	// 귀속자별 최다 가맹점
	prefix := fmt.Sprintf("%04d-%02d", year, month) + "%"
	mrows, err := s.query(`
SELECT COALESCE(m.name,'(미지정)'),
       CASE WHEN t.merchant='' THEN '(내용 없음)' ELSE t.merchant END, SUM(t.amount)
FROM transactions t LEFT JOIN members m ON m.id = t.member_id
WHERE t.date LIKE ? AND t.direction='expense'
GROUP BY 1, 2`, prefix)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	type ma struct {
		name string
		amt  int64
	}
	topMerchant := map[string]ma{}
	for mrows.Next() {
		var member, merchant string
		var amt int64
		if err := mrows.Scan(&member, &merchant, &amt); err != nil {
			return nil, err
		}
		if cur, ok := topMerchant[member]; !ok || amt > cur.amt {
			topMerchant[member] = ma{merchant, amt}
		}
	}
	if err := mrows.Err(); err != nil {
		return nil, err
	}

	var grand int64
	for _, g := range mcb {
		grand += g.Total
	}

	out := make([]MemberStat, 0, len(mcb))
	for _, g := range mcb {
		st := MemberStat{Member: g.Card, Total: g.Total, Prev: prev[g.Card]}
		if len(g.Categories) > 0 {
			st.TopCategory = g.Categories[0].Name
			st.TopCategoryAmount = g.Categories[0].Amount
		}
		if tm, ok := topMerchant[g.Card]; ok {
			st.TopMerchant = tm.name
			st.TopMerchantAmount = tm.amt
		}
		if grand > 0 {
			st.Share = int(g.Total * 100 / grand)
		}
		out = append(out, st)
	}
	return out, nil
}

// scanNamed 는 (이름, 금액) 두 컬럼을 반환하는 쿼리 결과를 NamedAmount 목록으로 읽는다.
func (s *Store) scanNamed(query string, args ...interface{}) ([]NamedAmount, error) {
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NamedAmount{}
	for rows.Next() {
		na := NamedAmount{Kind: "expense"}
		if err := rows.Scan(&na.Name, &na.Amount); err != nil {
			return nil, err
		}
		out = append(out, na)
	}
	return out, rows.Err()
}

// CategoryDetail 은 카테고리 한 개의 상세 분석(드릴다운).
// 주 카테고리를 고르면 하위 부 지출까지 합산하고, BySub 에 부별 구성을 담는다.
type CategoryDetail struct {
	CategoryID   int64         `json:"categoryId"`
	Category     string        `json:"category"` // 표시 이름(부면 "주 > 부")
	IsMain       bool          `json:"isMain"`   // 주 카테고리인지
	BySub        []NamedAmount `json:"bySub"`    // 하위 부별 지출(주일 때만, 자기 직접 지출은 "(직접)")
	Label        string        `json:"label"`     // 기간 표시("8월", "최근 30일", "7월")
	PrevLabel    string        `json:"prevLabel"` // 비교 기간 표시("전월", "이전 30일")
	Total        int64         `json:"total"`     // 기간 지출
	Prev         int64         `json:"prev"`      // 비교 기간 지출
	Share        int           `json:"share"`     // 기간 총지출 대비 비중(%)
	Budget       int64         `json:"budget"`    // 유효 예산(월 기간만, 없으면 0)
	// BudgetSpent 는 예산 판정에 쓰는 지출: 바구니에서 낸 몫을 뺀 것(예산 화면 BudgetStatuses 와 같은 식).
	BudgetSpent int64 `json:"budgetSpent"`
	BudgetPct   int   `json:"budgetPct"` // 예산 사용률(%)
	Over        bool  `json:"over"`      // 예산 초과
	ByMember     []NamedAmount `json:"byMember"`
	ByPayment    []NamedAmount `json:"byPayment"`
	TopMerchants []NamedAmount `json:"topMerchants"`
	Months       []string      `json:"months"` // 추이 라벨(오래된→최신)
	Trend        []int64       `json:"trend"`  // 카테고리 월별 지출(length=len(Months))
	// TotalTrend 는 그 달 전체 지출, ShareTrend 는 그 달 전체 지출 중 이 카테고리 비율(%, 소수 첫째 자리).
	// 전체 지출이 없는 달은 비율 0.
	TotalTrend []int64   `json:"totalTrend"`
	ShareTrend []float64 `json:"shareTrend"`
}

// catScope/catScopeT 는 카테고리 하나를 고를 때 그 하위 부까지 포함하는 조건절.
// 파라미터를 두 번(categoryID, categoryID) 넘겨야 한다.
const (
	catScope  = `category_id IN (SELECT id FROM categories WHERE id=? OR parent_id=?)`
	catScopeT = `t.category_id IN (SELECT id FROM categories WHERE id=? OR parent_id=?)`
)

func firstOfMonth(y, m int) time.Time { return time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC) }
func lastOfMonth(y, m int) time.Time  { return firstOfMonth(y, m).AddDate(0, 1, -1) }
func prevMonthOf(y, m int) (int, int) {
	if m == 1 {
		return y - 1, 12
	}
	return y, m - 1
}

// detailRange 는 카테고리 상세의 기간 범위·비교 기간·표시 이름.
type detailRange struct {
	From, To, PrevFrom, PrevTo time.Time
	Label, PrevLabel           string
	BudgetMonth                string // 예산을 적용할 달 "YYYY-MM" (달력상 한 달이 아니면 "")
	AnchorY, AnchorM           int    // 월별 추이의 기준 달
}

// categoryDetailRange 는 period(month|prev|recent30)에 따른 기간을 정한다.
// 상세 집계(CategoryDetail)와 막대 거래 목록(CategoryDetailTx)이 같은 범위를 써야 금액이 맞는다.
func categoryDetailRange(year, month int, period string, today time.Time) detailRange {
	var r detailRange
	switch period {
	case "recent30":
		r.To = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
		r.From = r.To.AddDate(0, 0, -29)
		r.PrevTo = r.From.AddDate(0, 0, -1)
		r.PrevFrom = r.PrevTo.AddDate(0, 0, -29)
		r.Label, r.PrevLabel = "최근 30일", "이전 30일"
		r.AnchorY, r.AnchorM = r.To.Year(), int(r.To.Month())
	case "prev":
		py, pm := prevMonthOf(year, month)
		r.From, r.To = firstOfMonth(py, pm), lastOfMonth(py, pm)
		ppy, ppm := prevMonthOf(py, pm)
		r.PrevFrom, r.PrevTo = firstOfMonth(ppy, ppm), lastOfMonth(ppy, ppm)
		r.Label, r.PrevLabel = fmt.Sprintf("%d월", pm), "전월"
		r.BudgetMonth = fmt.Sprintf("%04d-%02d", py, pm)
		r.AnchorY, r.AnchorM = py, pm
	default: // month
		r.From, r.To = firstOfMonth(year, month), lastOfMonth(year, month)
		py, pm := prevMonthOf(year, month)
		r.PrevFrom, r.PrevTo = firstOfMonth(py, pm), lastOfMonth(py, pm)
		r.Label, r.PrevLabel = fmt.Sprintf("%d월", month), "전월"
		r.BudgetMonth = fmt.Sprintf("%04d-%02d", year, month)
		r.AnchorY, r.AnchorM = year, month
	}
	return r
}

// detailNameExpr 는 카테고리 상세 막대(무엇에·누가·어느 카드로·어디서)의 항목 이름 식.
// 집계와 거래 목록이 같은 식을 써야 막대 금액과 목록 합계가 어긋나지 않는다.
// pmAlias 는 payment_methods 조인 별칭(집계 쪽 pm, 거래 목록 쪽 p). 부는 categories 별칭 c 를 쓴다.
func detailNameExpr(by, pmAlias string) string {
	switch by {
	case BreakMember:
		return nameMember
	case BreakPayment:
		return `COALESCE(` + pmAlias + `.name,'(미지정)')`
	case BreakSub:
		return `CASE WHEN c.parent_id IS NULL THEN '(직접)' ELSE c.name END`
	default: // merchant
		return `CASE WHEN t.merchant='' THEN '(내용 없음)' ELSE t.merchant END`
	}
}

// CategoryDetailTx 는 카테고리 상세 막대 한 줄(by 기준 항목 key)에 해당하는 기간 거래 목록.
// 막대를 눌러 "이 기간에 이 사람(카드·가맹점·부)이 이 카테고리에 쓴 내역"을 열어 볼 때 쓴다.
// 주 카테고리면 하위 부 지출까지 포함한다. by 는 sub|merchant|member|payment.
func (s *Store) CategoryDetailTx(year, month int, categoryID int64, period string, today time.Time, by, key string) ([]Transaction, error) {
	r := categoryDetailRange(year, month, period, today)
	q := txSelect + `WHERE ` + catScopeT + ` AND t.direction='expense'
AND t.date >= ? AND t.date <= ? AND ` + detailNameExpr(by, "p") + ` = ?
ORDER BY t.date, t.id`
	return s.scanTxList(q, categoryID, categoryID, r.From.Format(dateLayout), r.To.Format(dateLayout), key)
}

// CategoryDetail 은 카테고리 하나를 골라 기간(period: month|prev|recent30) 기준으로
// 총액·비중·이전 기간/예산 대비, 귀속자·결제수단·가맹점 분해, 최근 n개월 추이를 돌려준다.
// 예산은 달력상 한 달과 일치하는 기간(month/prev)에만 적용한다. n<1 이면 6.
func (s *Store) CategoryDetail(year, month int, categoryID int64, period string, today time.Time, n int) (CategoryDetail, error) {
	if n < 1 {
		n = 6
	}
	d := CategoryDetail{CategoryID: categoryID, ByMember: []NamedAmount{}, ByPayment: []NamedAmount{}, TopMerchants: []NamedAmount{}}

	// 기간 범위 결정
	r := categoryDetailRange(year, month, period, today)
	d.Label, d.PrevLabel = r.Label, r.PrevLabel
	budgetMonth, anchorY, anchorM := r.BudgetMonth, r.AnchorY, r.AnchorM
	fromS, toS := r.From.Format(dateLayout), r.To.Format(dateLayout)
	pFromS, pToS := r.PrevFrom.Format(dateLayout), r.PrevTo.Format(dateLayout)

	// 최근 n개월 추이의 달 (기간 종료가 속한 달을 기준으로)
	months := make([]string, n)
	idx := map[string]int{}
	tt := firstOfMonth(anchorY, anchorM)
	for i := n - 1; i >= 0; i-- {
		key := tt.Format("2006-01")
		months[i] = key
		idx[key] = i
		tt = tt.AddDate(0, -1, 0)
	}
	d.Months = months
	d.Trend = make([]int64, n)
	d.TotalTrend = make([]int64, n)
	d.ShareTrend = make([]float64, n)
	// monthly 는 달별 합계를 dst 에 채운다(추이 밖의 달은 버린다).
	monthly := func(dst []int64, query string, args ...interface{}) error {
		rows, err := s.query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ym string
			var amt int64
			if err := rows.Scan(&ym, &amt); err != nil {
				return err
			}
			if i, ok := idx[ym]; ok {
				dst[i] = amt
			}
		}
		return rows.Err()
	}

	// 서로 상관없는 조회 — 동시에 돌린다(각자 d 의 다른 칸이나 자기 변수에만 쓴다)
	var (
		parentName sql.NullString
		grand      int64
		budgets    map[string]int64
		bySub      []NamedAmount
	)
	err := parallel(
		// 표시 이름(부면 "주 > 부")과 주/부 여부
		func() error {
			return s.queryRow(`
SELECT c.name, p.name FROM categories c LEFT JOIN categories p ON p.id = c.parent_id
WHERE c.id=?`, categoryID).Scan(&d.Category, &parentName)
		},
		// 기간 / 이전 기간 합계 (주면 하위 부 지출까지 포함)
		func() error {
			return s.queryRow(`
SELECT COALESCE(SUM(amount),0) FROM transactions
WHERE `+catScope+` AND direction='expense' AND date >= ? AND date <= ?`,
				categoryID, categoryID, fromS, toS).Scan(&d.Total)
		},
		func() error {
			return s.queryRow(`
SELECT COALESCE(SUM(`+netSpend+`),0) FROM transactions t `+basketSpendJoin+`
WHERE `+catScopeT+` AND t.direction='expense' AND t.date >= ? AND t.date <= ?`,
				categoryID, categoryID, fromS, toS).Scan(&d.BudgetSpent)
		},
		func() error {
			return s.queryRow(`
SELECT COALESCE(SUM(amount),0) FROM transactions
WHERE `+catScope+` AND direction='expense' AND date >= ? AND date <= ?`,
				categoryID, categoryID, pFromS, pToS).Scan(&d.Prev)
		},
		// 기간 총 지출(비중의 분모)
		func() error {
			return s.queryRow(`
SELECT COALESCE(SUM(amount),0) FROM transactions
WHERE direction='expense' AND date >= ? AND date <= ?`, fromS, toS).Scan(&grand)
		},
		// 예산(월 기간만): 월 전용과 매월 기본
		func() error {
			if budgetMonth == "" {
				return nil
			}
			rows, err := s.query(`SELECT ym, amount FROM budgets WHERE category_id=? AND (ym=? OR ym=?)`,
				categoryID, budgetDefault, budgetMonth)
			if err != nil {
				return err
			}
			defer rows.Close()
			budgets = map[string]int64{}
			for rows.Next() {
				var ym string
				var amt int64
				if err := rows.Scan(&ym, &amt); err != nil {
					return err
				}
				budgets[ym] = amt
			}
			return rows.Err()
		},
		// 귀속자별 / 결제수단별 / 상위 가맹점 (기간 범위, 주면 하위 부 포함)
		func() (err error) {
			d.ByMember, err = s.scanNamed(`
SELECT `+detailNameExpr(BreakMember, "pm")+`, SUM(t.amount)
FROM transactions t `+joinMember+`
WHERE `+catScopeT+` AND t.direction='expense' AND t.date >= ? AND t.date <= ?
GROUP BY 1 ORDER BY SUM(t.amount) DESC`, categoryID, categoryID, fromS, toS)
			return
		},
		func() (err error) {
			d.ByPayment, err = s.scanNamed(`
SELECT `+detailNameExpr(BreakPayment, "pm")+`, SUM(t.amount)
FROM transactions t `+joinPayment+`
WHERE `+catScopeT+` AND t.direction='expense' AND t.date >= ? AND t.date <= ?
GROUP BY 1 ORDER BY SUM(t.amount) DESC`, categoryID, categoryID, fromS, toS)
			return
		},
		func() (err error) {
			d.TopMerchants, err = s.scanNamed(`
SELECT `+detailNameExpr(BreakMerchant, "pm")+`, SUM(t.amount)
FROM transactions t
WHERE `+catScopeT+` AND t.direction='expense' AND t.date >= ? AND t.date <= ?
GROUP BY 1 ORDER BY SUM(t.amount) DESC LIMIT 10`, categoryID, categoryID, fromS, toS)
			return
		},
		// 하위 부별 구성(주에 직접 붙은 지출은 "(직접)"). 주인지 아직 모르니 읽어 두고 주일 때만 쓴다.
		func() (err error) {
			bySub, err = s.scanNamed(`
SELECT `+detailNameExpr(BreakSub, "pm")+`, SUM(t.amount)
FROM transactions t JOIN categories c ON c.id = t.category_id
WHERE `+catScopeT+` AND t.direction='expense' AND t.date >= ? AND t.date <= ?
GROUP BY 1 ORDER BY SUM(t.amount) DESC`, categoryID, categoryID, fromS, toS)
			return
		},
		// 월별 추이: 이 카테고리 지출과 그 달 전체 지출
		func() error {
			return monthly(d.Trend, `
SELECT substr(date,1,7), SUM(amount) FROM transactions
WHERE `+catScope+` AND direction='expense' AND substr(date,1,7) >= ? AND substr(date,1,7) <= ?
GROUP BY 1`, categoryID, categoryID, months[0], months[n-1])
		},
		func() error {
			return monthly(d.TotalTrend, `
SELECT substr(date,1,7), SUM(amount) FROM transactions
WHERE direction='expense' AND substr(date,1,7) >= ? AND substr(date,1,7) <= ?
GROUP BY 1`, months[0], months[n-1])
		},
	)
	if err != nil {
		return d, err
	}

	if parentName.Valid {
		d.Category = parentName.String + " > " + d.Category
	} else {
		d.IsMain = true
	}
	// 기간 총 지출 대비 비중
	if grand > 0 {
		d.Share = int(d.Total * 100 / grand)
	}
	// 유효 예산: 월 전용 우선, 없으면 매월 기본. 주 카테고리의 예산은 하위 부 지출까지 합산한 Total 로 판정한다.
	if amt, ok := budgets[budgetMonth]; ok && budgetMonth != "" {
		d.Budget = amt
	} else if amt, ok := budgets[budgetDefault]; ok {
		d.Budget = amt
	}
	if d.Budget > 0 {
		d.BudgetPct = int(d.BudgetSpent * 100 / d.Budget)
		d.Over = d.BudgetSpent > d.Budget
	}
	d.BySub = []NamedAmount{}
	if d.IsMain && bySub != nil {
		d.BySub = bySub
	}
	for i := range d.Trend {
		d.ShareTrend[i] = sharePct(d.Trend[i], d.TotalTrend[i])
	}
	return d, nil
}

// sharePct 는 part 가 whole 의 몇 %인지(소수 첫째 자리 반올림). whole 이 0 이면 0.
func sharePct(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return math.Round(float64(part)*1000/float64(whole)) / 10
}
