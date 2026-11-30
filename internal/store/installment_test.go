package store

import (
	"reflect"
	"testing"
)

func TestInstallmentAmounts(t *testing.T) {
	cases := []struct {
		amount       int64
		months, rate int
		want         []int64
	}{
		// 무이자: 끝전(2원)은 1회차에
		{800000, 3, 0, []int64{266668, 266666, 266666}},
		// 연 12% = 월 1%: 남은 원금 100만 → 1만, 666,666 → 6,666, 333,333 → 3,333
		{1000000, 3, 1200, []int64{343334, 339999, 336666}},
		// 일시불
		{50000, 0, 0, []int64{50000}},
		{50000, 1, 1200, []int64{50000}},
	}
	for _, c := range cases {
		got := installmentAmounts(c.amount, c.months, c.rate)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("installmentAmounts(%d, %d, %d) = %v, want %v", c.amount, c.months, c.rate, got, c.want)
		}
		if c.rate == 0 {
			var sum int64
			for _, v := range got {
				sum += v
			}
			if sum != c.amount {
				t.Errorf("무이자 합계 %d != %d", sum, c.amount)
			}
		}
	}
}

func TestInstallmentParts(t *testing.T) {
	// 이용기간 19일 시작(결제일 1일) 카드로 11/1 에 3개월
	parts := installmentParts(date("2026-11-01"), 800000, 3, 0, 19)
	want := []struct{ date, start, end, due string }{
		{"2026-11-01", "2026-10-19", "2026-11-18", "2026-12-01"},
		{"2026-11-19", "2026-11-19", "2026-12-18", "2027-01-01"},
		{"2026-12-19", "2026-12-19", "2027-01-18", "2027-02-01"},
	}
	pm := PaymentMethod{Type: "card", BillingDay: 1, StatementStartDay: 19}
	for i, w := range want {
		p := parts[i]
		if p.Seq != i+1 || fmtDay(p.Date) != w.date || fmtDay(p.Start) != w.start || fmtDay(p.End) != w.end {
			t.Errorf("회차 %d: %d %s %s~%s", i+1, p.Seq, fmtDay(p.Date), fmtDay(p.Start), fmtDay(p.End))
		}
		if due := fmtDay(installmentDue(pm, p)); due != w.due {
			t.Errorf("회차 %d 출금일 %s, want %s", i+1, due, w.due)
		}
		// 회차의 이용기간은 자금 계획 청구서의 이용기간과 같아야 한다
		due := installmentDue(pm, p)
		if bs, be := cardBillPeriod(pm, due.Year(), due.Month()); !bs.Equal(p.Start) || !be.Equal(p.End) {
			t.Errorf("회차 %d 이용기간이 청구서와 다름: %s~%s", i+1, fmtDay(bs), fmtDay(be))
		}
	}
	// 12/10 에 미리 갚으면: 12/1 에 나간 1회차는 그대로, 2·3회차는 갚은 것
	got := []bool{}
	for _, p := range parts {
		got = append(got, partPrepaid("2026-12-10", pm, p))
	}
	if !reflect.DeepEqual(got, []bool{false, true, true}) {
		t.Errorf("선결제 판정 %v", got)
	}

	// 말일 시작(31일) 카드도 이용기간이 빈틈없이 이어진다
	ps := installmentParts(date("2027-01-31"), 120000, 12, 0, 31)
	for i := 1; i < len(ps); i++ {
		if !ps[i].Start.Equal(ps[i-1].End.AddDate(0, 0, 1)) {
			t.Errorf("31일 시작 %d회차: %s (앞 회차 끝 %s)", i+1, fmtDay(ps[i].Start), fmtDay(ps[i-1].End))
		}
	}
}

func TestValidateInstallment(t *testing.T) {
	ok := []Transaction{{}, {InstallmentMonths: 2}, {InstallmentMonths: 36, InstallmentRateBP: 2400}}
	bad := []Transaction{{InstallmentMonths: 1}, {InstallmentMonths: 37}, {InstallmentMonths: 3, InstallmentRateBP: 2401}, {InstallmentRateBP: -1}}
	for _, tx := range ok {
		if err := ValidateInstallment(tx); err != nil {
			t.Errorf("%+v: %v", tx, err)
		}
	}
	for _, tx := range bad {
		if ValidateInstallment(tx) == nil {
			t.Errorf("%d개월 %dbp 가 통과함", tx.InstallmentMonths, tx.InstallmentRateBP)
		}
	}
}
