package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sobi/internal/classifier"
	"sobi/internal/store"
)

// ---- 카드 알림 ----
//
// 모바일 앱이 카드 결제 알림을 읽어 AddCardAlert 로 보낸다. 저장·중복 방지는 store(cardalerts.go).

// AddCardAlert 는 결제 알림 하나를 거래로 등록한다. 애매하면 등록하지 않고 확인 대기로 남긴다.
// 같은 알림(Key)을 다시 보내면 전에 처리한 결과를 돌려준다.
func (a *App) AddCardAlert(in store.CardAlert) (store.CardAlert, error) {
	if err := a.ensure(); err != nil {
		return in, err
	}
	in.Card = strings.TrimSpace(in.Card)
	splitInstallment(&in)
	if _, err := time.Parse("2006-01-02", in.Date); err != nil || in.Key == "" || in.Amount < 0 {
		return in, fmt.Errorf("알림의 날짜나 금액이 올바르지 않습니다")
	}
	if old, found, err := a.st.CardAlertByKey(in.Key); err != nil || found {
		return old, err
	}
	in.TransactionID, in.PaymentMethodID = nil, nil
	reason, err := a.reviewCardAlert(&in)
	if err != nil {
		logIf("AddCardAlert", err)
		return in, err
	}
	in.Status, in.Reason = store.AlertPending, reason
	var t *store.Transaction
	if reason == "" {
		in.Status = store.AlertPosted
		if t, err = a.alertTx(in); err != nil {
			return in, err
		}
	}
	out, err := a.st.SaveCardAlert(in, t)
	logIf("AddCardAlert", err)
	return out, err
}

// reviewCardAlert 는 결제수단을 찾아 채우고, 바로 등록하면 안 되는 이유를 돌려준다(없으면 "").
func (a *App) reviewCardAlert(in *store.CardAlert) (string, error) {
	pm, err := a.st.MatchAlertCard(in.Card, in.Merchant, time.Now().Format("2006-01-02"))
	if err != nil {
		return "", err
	}
	in.PaymentMethodID = pm
	switch {
	case in.Kind == "cancel":
		if pm != nil {
			t, err := a.st.AlertCancelled(in.Date, in.Merchant, in.Amount, *pm)
			if err != nil {
				return "", err
			}
			if t != nil {
				in.TransactionID = &t.ID
				return fmt.Sprintf("결제 취소 — %s %s 거래로 보입니다", t.Date, t.Merchant), nil
			}
		}
		return "결제 취소 — 원래 거래를 찾지 못했습니다", nil
	case in.Kind != "approve" || in.Amount == 0:
		return "금액을 읽지 못했습니다", nil
	case store.ValidateInstallment(store.Transaction{InstallmentMonths: in.InstallmentMonths}) != nil:
		in.InstallmentMonths = 0
		return "할부 개월 수를 읽지 못했습니다", nil
	case pm == nil:
		return "어느 카드인지 골라 주세요", nil
	}
	dup, err := a.st.AlertDuplicate(in.Date, in.Amount, *pm)
	if err != nil {
		return "", err
	}
	if dup != nil {
		return fmt.Sprintf("이미 있는 기록과 같아 보입니다 — %s %s", dup.Date, dup.Merchant), nil
	}
	if isTransitMerchant(in.Merchant) {
		subs, err := a.st.ListSubscriptions()
		if err != nil {
			return "", err
		}
		for _, s := range subs {
			if s.Kind == store.KindTransit && s.Active && (s.PaymentMethodID == nil || *s.PaymentMethodID == *pm) {
				return "교통카드 요금은 매달 따로 기록됩니다", nil
			}
		}
	}
	return "", nil
}

// 토스는 가맹점 뒤에 할부를 붙여 보낸다: "쿠팡(쿠페이)(일시불)", "가전매장(3개월)".
var installmentSuffix = regexp.MustCompile(`\s*\((?:일시불|(?:할부\s*)?(\d{1,2})\s*개월[^()]*)\)$`)

func splitInstallment(in *store.CardAlert) {
	in.Merchant = strings.TrimSpace(in.Merchant)
	m := installmentSuffix.FindStringSubmatch(in.Merchant)
	if m == nil || m[0] == in.Merchant {
		return
	}
	in.Merchant = strings.TrimSuffix(in.Merchant, m[0])
	if n, _ := strconv.Atoi(m[1]); n > 1 {
		in.InstallmentMonths = n
	}
}

func isTransitMerchant(m string) bool {
	for _, w := range []string{"교통", "지하철", "버스", "티머니", "캐시비", "이즐"} {
		if strings.Contains(m, w) {
			return true
		}
	}
	return false
}

// alertTx 는 알림으로 만들 거래. 분류는 학습된 규칙으로 채운다.
func (a *App) alertTx(in store.CardAlert) (*store.Transaction, error) {
	t := &store.Transaction{
		Date: in.Date, Amount: in.Amount, Direction: "expense", Merchant: in.Merchant,
		PaymentMethodID: in.PaymentMethodID, InstallmentMonths: in.InstallmentMonths,
	}
	rule, err := a.cl.Match(t.Merchant, t.Amount)
	if err != nil {
		return nil, err
	}
	classifier.Apply(t, rule)
	return t, nil
}

// ListCardAlerts 는 확인이 필요한 카드 알림.
func (a *App) ListCardAlerts() ([]store.CardAlert, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	out, err := a.st.PendingCardAlerts()
	logIf("ListCardAlerts", err)
	return out, err
}

// ResolveCardAlert 는 확인 대기 알림을 처리한다.
//   - "add": paymentMethodID 카드의 지출로 등록한다. 고른 카드는 다음 알림부터 자동으로 쓴다(같은 카드사 카드가 여럿이면 같은 가맹점에서만).
//   - "cancel": 취소된 원래 거래를 지운다(삭제 취소로 되살릴 수 있다).
//   - "dismiss": 등록하지 않고 닫는다.
func (a *App) ResolveCardAlert(id int64, action string, paymentMethodID int64) (store.CardAlert, error) {
	if err := a.ensure(); err != nil {
		return store.CardAlert{}, err
	}
	in, err := a.st.GetCardAlert(id)
	if err != nil {
		return in, err
	}
	if in.Status != store.AlertPending {
		return in, fmt.Errorf("이미 처리한 알림입니다")
	}
	splitInstallment(&in)
	var t *store.Transaction
	switch action {
	case "add":
		if in.Kind != "approve" || in.Amount <= 0 || paymentMethodID <= 0 {
			return in, fmt.Errorf("등록할 수 없는 알림입니다. 거래를 직접 등록하세요")
		}
		in.PaymentMethodID = &paymentMethodID
		if t, err = a.alertTx(in); err != nil {
			return in, err
		}
	case "cancel":
		if in.Kind != "cancel" || in.TransactionID == nil {
			return in, fmt.Errorf("취소할 거래를 찾지 못했습니다")
		}
		if err := a.DeleteTransaction(*in.TransactionID); err != nil {
			return in, err
		}
		in.TransactionID = nil
	case "dismiss":
	default:
		return in, fmt.Errorf("알 수 없는 처리입니다: %s", action)
	}
	out, err := a.st.ResolveCardAlert(in, t)
	logIf("ResolveCardAlert", err)
	return out, err
}
