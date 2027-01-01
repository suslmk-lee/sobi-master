package app

import (
	"time"

	"sobi/internal/store"
)

// ---- 지역화폐 지갑 ---- 계산·저장은 store(wallets.go).

func (a *App) ListLocalWallets() ([]store.WalletStatus, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	out, err := a.st.WalletStatuses(time.Now())
	logIf("ListLocalWallets", err)
	return out, err
}

func (a *App) SaveLocalWallet(w store.LocalWallet) (store.LocalWallet, error) {
	if err := a.ensure(); err != nil {
		return w, err
	}
	out, err := a.st.SaveLocalWallet(w)
	logIf("SaveLocalWallet", err)
	return out, err
}

func (a *App) DeleteLocalWallet(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteLocalWallet(id)
}

// GetWalletEntries 는 지갑 하나의 충전·잔액 맞추기 기록(최근 것 먼저).
func (a *App) GetWalletEntries(walletID int64) ([]store.WalletEntry, error) {
	if err := a.ensure(); err != nil {
		return nil, err
	}
	return a.st.WalletEntries(walletID)
}

func (a *App) SaveWalletCharge(e store.WalletEntry) (store.WalletEntry, error) {
	if err := a.ensure(); err != nil {
		return e, err
	}
	out, err := a.st.SaveWalletCharge(e)
	logIf("SaveWalletCharge", err)
	return out, err
}

func (a *App) DeleteWalletEntry(id int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	return a.st.DeleteWalletEntry(id)
}

// AdjustWallet 은 지갑 잔액을 실제 금액에 맞춘다(차이를 오늘 날짜로 기록).
func (a *App) AdjustWallet(walletID, balance int64) error {
	if err := a.ensure(); err != nil {
		return err
	}
	err := a.st.AdjustWallet(walletID, balance, time.Now())
	logIf("AdjustWallet", err)
	return err
}
