package repository

import "time"

func (s Sessions) now() time.Time {
	if s.BoardingTime != nil {
		return s.BoardingTime()
	}
	return time.Now()
}

// Проверяем локальное решение о выписке и сумму платежа уже после запроса
// поставщику. Полный возврат платных строк не аннулирует бесплатный билет.
func (p Profile) issuedAndPaid(o order) (bool, error) {
	lines, err := p.issuedLines(o)
	if err != nil || len(lines) != len(o.Trip.Quote.Lines) || o.OrderStatus != "complete" {
		return false, err
	}
	free := true
	for _, l := range lines {
		if l.status == "cancelled" || l.status == "used" {
			continue
		}
		if l.phase != "done" || !l.confirmed.Valid || l.number == "" || (l.status != "issued" && l.status != "booked") {
			return false, nil
		}
		for _, line := range o.Trip.Quote.Lines {
			if line.ServiceID == l.id && line.TotalKopecks != 0 {
				free = false
			}
		}
	}
	var paid bool
	err = p.tx.QueryRowContext(p.ctx, `SELECT EXISTS(SELECT 1 FROM payments
 WHERE order_id=? AND quote_version=? AND amount_kopecks=? AND verified_at IS NOT NULL
 AND provider_id<>'' AND (status IN ('confirmed','refund_pending','partially_refunded') OR (status='refunded' AND ?)) FOR SHARE)`,
		o.OrderID, o.Trip.Quote.Version, o.Trip.Quote.TotalKopecks, free).Scan(&paid)
	return paid, err
}
