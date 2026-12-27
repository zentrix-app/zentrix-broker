package repository

import (
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

// scanTradingAccount scans one trading_accounts row; pgx.ErrNoRows is returned as is.
func scanTradingAccount(s rowScanner) (*entity.TradingAccount, error) {
	var acc entity.TradingAccount
	if err := s.Scan(
		&acc.ID,
		&acc.TenantID,
		&acc.TenantUserID,
		&acc.ExternalClientID,
		&acc.AccountNumber,
		&acc.Platform,
		&acc.AccountType,
		&acc.Currency,
		&acc.Status,
		&acc.CreatedAt,
		&acc.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &acc, nil
}
