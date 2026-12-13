package store

// ---- 삭제 취소 ----
//
// 거래를 지우면 거래를 가리키던 연결은 함께 지워지거나(선불권 충전 · 회비 · 바구니 '아님') 끊긴다
// (정기결제 처리 기록 · 교통카드 월 기록 · 바구니 장부 · 예정 지출). 삭제 취소는 거래를 원래 번호 그대로
// 다시 넣고 이 연결들을 모두 되살린다. 번호가 같아야 "그 거래 이후"로 세는 기준(회비의 paid_through_tx 등)이
// 흔들리지 않는다. 전부 한 DB 트랜잭션이라, 중간에 실패하면 아무것도 바뀌지 않고 다시 시도할 수 있다.

type deletedRef struct {
	Key  int64  // 행 id, 또는 (정기결제·교통카드) subscription_id
	YM   string // 정기결제·교통카드 월 기록의 달
	TxID int64
}

// DeletedLinks 는 지울 거래들에 걸린 연결(삭제 취소 때 되살린다).
type DeletedLinks struct {
	Prepaid   map[int64]PrepaidLink // 거래 id → 선불권 충전
	Dues      map[int64]DuesLink    // 거래 id → 회비 연결
	Dismissed map[int64]string      // 거래 id → 바구니 '아님' 표시 시각
	Posts     []deletedRef          // 정기결제 처리 기록 (subscription_id, ym)
	Transit   []deletedRef          // 교통카드 월 기록 (subscription_id, ym)
	Basket    []deletedRef          // 바구니 장부 행 id
	Planned   []deletedRef          // 예정 지출 id
}

// PrepaidLink 는 거래 하나의 선불권 충전 연결.
type PrepaidLink struct {
	PassID int64
	Credit int64
}

// DeletedLinksFor 는 거래 ids 에 걸린 연결을 모두 읽어 둔다(지우기 전에 부른다).
func (s *Store) DeletedLinksFor(ids []int64) (DeletedLinks, error) {
	l := DeletedLinks{Prepaid: map[int64]PrepaidLink{}, Dues: map[int64]DuesLink{}, Dismissed: map[int64]string{}}
	for start := 0; start < len(ids); start += idChunk {
		end := min(start+idChunk, len(ids))
		ph, args := idPlaceholders(ids[start:end])
		in := ` WHERE transaction_id IN (` + ph + `)`
		err := parallel(
			func() error {
				return s.scanEach(`SELECT transaction_id, pass_id, credit FROM prepaid_charges`+in, args, func(sc rowScanner) error {
					var tid int64
					var p PrepaidLink
					err := sc.Scan(&tid, &p.PassID, &p.Credit)
					l.Prepaid[tid] = p
					return err
				})
			},
			func() error {
				return s.scanEach(`SELECT transaction_id, subscription_id, state FROM dues_links`+in, args, func(sc rowScanner) error {
					var d DuesLink
					err := sc.Scan(&d.TransactionID, &d.SubscriptionID, &d.State)
					l.Dues[d.TransactionID] = d
					return err
				})
			},
			func() error {
				return s.scanEach(`SELECT transaction_id, created_at FROM basket_dismissed`+in, args, func(sc rowScanner) error {
					var tid int64
					var at string
					err := sc.Scan(&tid, &at)
					l.Dismissed[tid] = at
					return err
				})
			},
			func() error {
				return s.scanEach(`SELECT subscription_id, ym, transaction_id FROM subscription_posts`+in, args, refInto(&l.Posts, true))
			},
			func() error {
				return s.scanEach(`SELECT subscription_id, ym, transaction_id FROM transit_months`+in, args, refInto(&l.Transit, true))
			},
			func() error {
				return s.scanEach(`SELECT id, transaction_id FROM basket_entries`+in, args, refInto(&l.Basket, false))
			},
			func() error {
				return s.scanEach(`SELECT id, transaction_id FROM planned_expenses`+in, args, refInto(&l.Planned, false))
			},
		)
		if err != nil {
			return l, err
		}
	}
	return l, nil
}

func refInto(dst *[]deletedRef, withYM bool) func(rowScanner) error {
	return func(sc rowScanner) error {
		var r deletedRef
		var err error
		if withYM {
			err = sc.Scan(&r.Key, &r.YM, &r.TxID)
		} else {
			err = sc.Scan(&r.Key, &r.TxID)
		}
		*dst = append(*dst, r)
		return err
	}
}

// scanEach 는 질의 결과 한 줄마다 fn 을 부른다.
func (s *Store) scanEach(q string, args []interface{}, fn func(rowScanner) error) error {
	rows, err := s.query(q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

const insertTxWithIDSQL = `
INSERT INTO transactions(id, date, amount, direction, merchant, memo, member_id, category_id, payment_method_id, source, auto_classified, exclude_perf, paid_at, installment_months, installment_rate_bp)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

// RestoreDeleted 는 지운 거래들을 원래 번호로 다시 넣고 연결을 되살린다. 한 DB 트랜잭션이라 실패하면 아무것도
// 바뀌지 않는다. 그 사이 지워진 선불권·회비·바구니처럼 되살릴 곳이 없는 연결은 건너뛴다.
func (s *Store) RestoreDeleted(txs []Transaction, l DeletedLinks) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exec := func(q string, args ...interface{}) error {
		_, err := tx.Exec(pq(q), args...)
		return err
	}
	now := nowFunc().Format("2006-01-02 15:04:05")
	for _, t := range txs {
		if err := exec(insertTxWithIDSQL, append([]interface{}{t.ID}, insertTxArgs(t)...)...); err != nil {
			return err
		}
		if p, ok := l.Prepaid[t.ID]; ok {
			if err := exec(`INSERT INTO prepaid_charges(transaction_id, pass_id, credit)
SELECT ?, id, ? FROM prepaid_passes WHERE id = ? ON CONFLICT (transaction_id) DO NOTHING`, t.ID, p.Credit, p.PassID); err != nil {
				return err
			}
		}
		if d, ok := l.Dues[t.ID]; ok {
			if err := exec(`INSERT INTO dues_links(transaction_id, subscription_id, state, created_at)
SELECT ?, id, ?, ? FROM subscriptions WHERE id = ? AND kind = ? ON CONFLICT (transaction_id) DO NOTHING`,
				t.ID, d.State, now, d.SubscriptionID, KindDues); err != nil {
				return err
			}
		}
		if at, ok := l.Dismissed[t.ID]; ok {
			if err := exec(`INSERT INTO basket_dismissed(transaction_id, created_at) VALUES(?,?) ON CONFLICT (transaction_id) DO NOTHING`, t.ID, at); err != nil {
				return err
			}
		}
	}
	// 끊긴 연결은 그 사이 다른 거래가 차지하지 않았을 때만(아직 비어 있을 때만) 다시 잇는다
	for _, r := range l.Posts {
		if err := exec(`UPDATE subscription_posts SET transaction_id=? WHERE subscription_id=? AND ym=? AND transaction_id IS NULL`, r.TxID, r.Key, r.YM); err != nil {
			return err
		}
	}
	for _, r := range l.Transit {
		if err := exec(`UPDATE transit_months SET transaction_id=? WHERE subscription_id=? AND ym=? AND transaction_id IS NULL`, r.TxID, r.Key, r.YM); err != nil {
			return err
		}
	}
	for _, r := range l.Basket {
		if err := exec(`UPDATE basket_entries SET transaction_id=? WHERE id=? AND transaction_id IS NULL`, r.TxID, r.Key); err != nil {
			return err
		}
	}
	for _, r := range l.Planned {
		if err := exec(`UPDATE planned_expenses SET transaction_id=? WHERE id=? AND transaction_id IS NULL`, r.TxID, r.Key); err != nil {
			return err
		}
	}
	return tx.Commit()
}
