package store

import (
	"sort"
	"time"
)

// 카드 할부.
//
// 할부 거래는 산 날 한 줄로 저장하고 금액도 전액 그대로 둔다. 그래서 지출 통계·예산·낭비율·카드 실적은
// 산 날(산 달)에 전액이 들어간다. 카드 청구(자금 계획의 카드값, 청구서 상세, 카드별 남은 할부)만
// 이 파일의 회차 계산으로 나눠서 본다.

const (
	// MaxInstallmentMonths 는 입력할 수 있는 가장 긴 할부(개월). 스키마 CHECK 와 같다.
	MaxInstallmentMonths = 36
	// maxInstallmentRateBP 는 연 할부수수료율 상한(bp). 법정 최고금리 20% 에 여유를 둔 값.
	maxInstallmentRateBP = 2400
	// installmentLookbackMonths: 어떤 기간에 회차가 걸치는 할부를 찾을 때 거슬러 올라가는 달 수.
	// 가장 긴 할부의 마지막 회차가 산 달보다 최대 개월 수만큼 뒤에 오므로 그만큼 + 여유 1달.
	installmentLookbackMonths = MaxInstallmentMonths + 1
)

// installmentAmounts 는 할부 months 개월의 회차별 청구액(원금 + 수수료).
//   - 원금: 금액 ÷ 개월 수를 원 단위로 내리고, 나누고 남는 끝전은 1회차에 붙인다(카드사 대부분의 방식).
//   - 수수료: 회차마다 그 회차를 내기 전 남은 원금 × 연 수수료율 ÷ 12 (원 미만 버림).
//     카드사는 실제 날짜 수로 계산하므로 몇백 원 차이가 날 수 있다.
//
// months 가 2 보다 작으면(일시불) 금액 하나만 돌려준다.
func installmentAmounts(amount int64, months, rateBP int) []int64 {
	if months < 2 {
		return []int64{amount}
	}
	n := int64(months)
	base := amount / n
	out := make([]int64, months)
	remaining := amount
	for k := range out {
		principal := base
		if k == 0 {
			principal += amount % n
		}
		fee := remaining * int64(rateBP) / (10000 * 12)
		out[k] = principal + fee
		remaining -= principal
	}
	return out
}

// installmentPart 는 할부 한 회차.
type installmentPart struct {
	Seq int // 1부터
	// Date 는 청구서를 고를 때 쓰는 날짜: 1회차는 산 날(일시불과 같은 청구서), 그 뒤는 그 회차가 들어가는
	// 이용기간의 시작일. 청구서는 이용기간 안의 날짜로 거래를 모으므로 이 날짜 하나로 맞는 청구서에 들어간다.
	Date       time.Time
	Start, End time.Time // 그 회차가 들어가는 이용기간
	Amount     int64
}

// installmentParts 는 이용기간 시작일이 startDay 인 카드로 date 에 산 할부 건의 회차들.
// 1회차는 산 날이 속한 이용기간, k회차는 그 뒤 (k−1)번째 이용기간에 들어간다.
func installmentParts(date time.Time, amount int64, months, rateBP, startDay int) []installmentPart {
	amts := installmentAmounts(amount, months, rateBP)
	out := make([]installmentPart, len(amts))
	start, end := perfPeriod(date, startDay)
	for k, a := range amts {
		d := start
		if k == 0 {
			d = date
		}
		out[k] = installmentPart{Seq: k + 1, Date: d, Start: start, End: end, Amount: a}
		start, end = perfPeriod(end.AddDate(0, 0, 1), startDay)
	}
	return out
}

// installmentDue 는 회차 p 가 출금되는 약정 결제일. 자금 계획의 청구서(billPeriod)와 같은 규칙으로 찾는다.
// 결제일이 없는 카드면 이용기간 끝날을 대신 쓴다.
func installmentDue(pm PaymentMethod, p installmentPart) time.Time {
	if pm.BillingDay <= 0 {
		return p.End
	}
	m := monthStart(p.End).AddDate(0, billOffset(pm.BillingDay, StatementStartDay(pm)), 0)
	return nominalDue(m.Year(), m.Month(), pm.BillingDay)
}

// partPrepaid 는 회차 p 를 이미 갚았는지: 출금일이 납부일 이후(같은 날 포함)인 회차는 갚은 것, 그 전에 출금된
// 회차는 그대로 청구된 것. 할부 거래에 납부일(선결제)을 적으면 그날 남은 할부를 모두 갚은 것으로 보고,
// 일시불은 회차 하나짜리로 같은 규칙을 쓴다 — 이미 출금된 거래를 나중에 납부 처리해도 두 번 빠지지 않는다.
func partPrepaid(paidAt string, pm PaymentMethod, p installmentPart) bool {
	return paidAt != "" && paidAt <= fmtDay(installmentDue(pm, p))
}

// billPart 는 이용기간 [from, to] 청구서에 들어가는 할부 회차(없으면 ok=false).
func billPart(t Transaction, pm PaymentMethod, from, to string) (installmentPart, bool) {
	d, err := time.Parse(dateLayout, t.Date)
	if err != nil {
		return installmentPart{}, false
	}
	for _, p := range installmentParts(d, t.Amount, t.InstallmentMonths, t.InstallmentRateBP, StatementStartDay(pm)) {
		if pd := fmtDay(p.Date); pd >= from && pd <= to {
			return p, true
		}
	}
	return installmentPart{}, false
}

// CardBillTransactions 는 카드 청구서 한 장(이용기간 from~to)에 들어가는 거래.
//   - 일시불: 기간 안에 산 거래. BillAmount = Amount.
//   - 할부: 이 기간에 회차가 걸친 거래(더 일찍 산 것 포함). InstallmentSeq·BillAmount 에 이 청구서 몫을 채운다.
//
// 거래 자체(Amount 등)는 저장된 값 그대로라 수정 창에 그대로 넘겨도 된다. BillPrepaid 는 이 청구서 몫을
// 이미 갚았는지(선결제)로, 목록에서 빼는 데 쓴다.
func (s *Store) CardBillTransactions(pmID int64, from, to string) ([]Transaction, error) {
	fromT, err := time.Parse(dateLayout, from)
	if err != nil {
		return nil, err
	}
	instFrom := fmtDay(monthStart(fromT).AddDate(0, -installmentLookbackMonths, 0))
	// 청구액(cardDaySums)과 같은 거래만: 교통카드 월 기록 거래는 따로 출금되므로 뺀다
	var inRange, earlier []Transaction
	var pms []PaymentMethod
	err = parallel(
		func() (err error) {
			inRange, err = s.scanTxList(txSelect+`WHERE t.payment_method_id = ? AND t.direction = 'expense'
  AND t.date >= ? AND t.date <= ? AND `+transitTxFilter, pmID, from, to)
			return
		},
		func() (err error) {
			earlier, err = s.scanTxList(txSelect+`WHERE t.payment_method_id = ? AND t.direction = 'expense'
  AND t.installment_months > 0 AND t.date >= ? AND t.date < ? AND `+transitTxFilter, pmID, instFrom, from)
			return
		},
		func() (err error) { pms, err = s.ListPaymentMethods(); return },
	)
	if err != nil {
		return nil, err
	}
	var pm PaymentMethod
	for _, p := range pms {
		if p.ID == pmID {
			pm = p
		}
	}
	out := make([]Transaction, 0, len(inRange)+len(earlier))
	for _, t := range append(inRange, earlier...) {
		// 일시불은 회차 하나짜리 — 갚았는지는 할부와 같이 출금일과 견준다
		p, ok := billPart(t, pm, from, to)
		if !ok {
			continue
		}
		if t.InstallmentMonths >= 2 {
			t.InstallmentSeq = p.Seq
		}
		t.BillAmount = p.Amount
		t.BillPrepaid = partPrepaid(t.PaidAt, pm, p)
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].BillAmount > out[j].BillAmount })
	return out, nil
}

// installmentLeft 는 카드별로 아직 출금되지 않은(출금일이 today 이후, 오늘 포함) 할부 회차 합계·건수·마지막 출금일.
type installmentLeft struct {
	Amount int64
	Count  int
	Last   string
}

func (s *Store) installmentsLeft(pms []PaymentMethod, today time.Time) (map[int64]installmentLeft, error) {
	byID := make(map[int64]PaymentMethod, len(pms))
	for _, p := range pms {
		byID[p.ID] = p
	}
	todayStr := fmtDay(today)
	rows, err := s.query(`
SELECT payment_method_id, date, amount, installment_months, installment_rate_bp, paid_at
FROM transactions
WHERE direction = 'expense' AND installment_months > 0 AND payment_method_id IS NOT NULL AND date >= ?`,
		fmtDay(monthStart(today).AddDate(0, -installmentLookbackMonths, 0)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]installmentLeft{}
	for rows.Next() {
		var t Transaction
		var pmID int64
		if err := rows.Scan(&pmID, &t.Date, &t.Amount, &t.InstallmentMonths, &t.InstallmentRateBP, &t.PaidAt); err != nil {
			return nil, err
		}
		pm, ok := byID[pmID]
		if !ok || pm.Type != "card" {
			continue
		}
		d, err := time.Parse(dateLayout, t.Date)
		if err != nil {
			continue
		}
		cur := out[pmID]
		counted := false
		for _, p := range installmentParts(d, t.Amount, t.InstallmentMonths, t.InstallmentRateBP, StatementStartDay(pm)) {
			due := fmtDay(installmentDue(pm, p))
			if due < todayStr || partPrepaid(t.PaidAt, pm, p) {
				continue
			}
			cur.Amount += p.Amount
			if due > cur.Last {
				cur.Last = due
			}
			if !counted {
				cur.Count++
				counted = true
			}
		}
		if counted {
			out[pmID] = cur
		}
	}
	return out, rows.Err()
}
