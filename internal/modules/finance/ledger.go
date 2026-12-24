package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/db"
)

// Actor is the minimal caller identity the cross-module posters need. It mirrors
// the actor structs of the other modules without importing them.
type Actor struct {
	ID   *int64
	Name string
}

// Ledger is the surface the sales and payroll modules use to book money. It is an
// interface so those modules stay testable and do not depend on this package's
// internals.
type Ledger interface {
	PostSoPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, amount int64, paidAt time.Time, customerName string, actor Actor) error
	VoidSoPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, reason string) error
	PostPayrollPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, amount int64, paidOn time.Time, fundingSource, employeeName, reference string, actor Actor) error
	VoidPayrollPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, reason string) error
	PostFeePayoutInTx(ctx context.Context, q db.Querier, tenantID, payoutID int64, amount int64, paidAt time.Time, employeeName, reference string, actor Actor) error
	VoidFeePayoutInTx(ctx context.Context, q db.Querier, tenantID, payoutID int64, reason string) error
	CashTransactionIDForRef(ctx context.Context, q db.Querier, tenantID int64, refType string, refID int64) (int64, error)
}

// compile-time proof that the store satisfies the interface other modules use.
var _ Ledger = (*Store)(nil)

// postInTx is the one place that writes a ledger row on behalf of another module.
// Re-posting the same source id voids the previous row first, so a corrected
// payment never leaves two live entries behind.
func (s *Store) postInTx(ctx context.Context, q db.Querier, tenantID int64, actor Actor, in TrxInput, ownerType string) error {
	if in.Amount <= 0 {
		return ErrBadAmount
	}

	// Clear any previous live entry for this source.
	if in.RefID != nil {
		if ownerType != "" {
			if _, err := q.Exec(ctx, `
				UPDATE owner_transactions
				SET voided_at = now(), void_reason = 'Diperbarui'
				WHERE tenant_id = $1 AND ref_type = $2 AND ref_id = $3 AND voided_at IS NULL`,
				tenantID, in.RefType, *in.RefID); err != nil {
				return err
			}
		} else {
			if _, err := q.Exec(ctx, `
				UPDATE cash_transactions
				SET voided_at = now(), void_reason = 'Diperbarui'
				WHERE tenant_id = $1 AND ref_type = $2 AND ref_id = $3 AND voided_at IS NULL`,
				tenantID, in.RefType, *in.RefID); err != nil {
				return err
			}
		}
	}

	if ownerType != "" {
		// Callers resolve the category first; an unresolved one simply means the
		// entry has no category rather than guessing from the wording.
		_, err := q.Exec(ctx, `
			INSERT INTO owner_transactions (tenant_id, trx_date, type, category_id, amount, description,
			                                ref_type, ref_id, proof_file_id, created_by)
			VALUES ($1, $2::date, $3, $4, $5::numeric, NULLIF($6, ''), $7, $8, $9, $10)`,
			tenantID, in.TrxDate.Format("2006-01-02"), ownerType, in.CategoryID, in.Amount,
			strings.TrimSpace(in.Description), in.RefType, in.RefID, in.ProofID, actor.ID)
		return err
	}

	_, err := q.Exec(ctx, `
		INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount, description,
		                               ref_type, ref_id, proof_file_id, created_by)
		VALUES ($1, $2::date, $3, $4, $5::numeric, NULLIF($6, ''), $7, $8, $9, $10)`,
		tenantID, in.TrxDate.Format("2006-01-02"), in.Direction, in.CategoryID, in.Amount,
		strings.TrimSpace(in.Description), in.RefType, in.RefID, in.ProofID, actor.ID)
	return err
}

// voidInTx voids the live ledger row a source created, if there is one.
func (s *Store) voidInTx(ctx context.Context, q db.Querier, tenantID int64, refType string, refID int64, reason string) error {
	if _, err := q.Exec(ctx, `
		UPDATE cash_transactions SET voided_at = now(), void_reason = $4
		WHERE tenant_id = $1 AND ref_type = $2 AND ref_id = $3 AND voided_at IS NULL`,
		tenantID, refType, refID, reason); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `
		UPDATE owner_transactions SET voided_at = now(), void_reason = $4
		WHERE tenant_id = $1 AND ref_type = $2 AND ref_id = $3 AND voided_at IS NULL`,
		tenantID, refType, refID, reason)
	return err
}

// ------------------------------------------------------------------ sales orders

// PostSoPaymentInTx books a customer payment (DP, cicilan or pelunasan) as cash
// in on the operational book.
func (s *Store) PostSoPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, amount int64,
	paidAt time.Time, customerName string, actor Actor) error {
	catID, err := categoryID(ctx, q, tenantID, "operational", "in", "Pembayaran Pelanggan")
	if err != nil {
		return err
	}
	desc := "Pembayaran sales order"
	if strings.TrimSpace(customerName) != "" {
		desc += " — " + customerName
	}

	return s.postInTx(ctx, q, tenantID, actor, TrxInput{
		TrxDate:     paidAt,
		Direction:   "in",
		CategoryID:  catID,
		Amount:      amount,
		Description: desc,
		RefType:     "so_payment",
		RefID:       &paymentID,
	}, "")
}

// VoidSoPaymentInTx removes the cash-in when a payment record is deleted.
func (s *Store) VoidSoPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, reason string) error {
	return s.voidInTx(ctx, q, tenantID, "so_payment", paymentID, reason)
}

// ------------------------------------------------------------------ payroll

// PostPayrollPaymentInTx books a salary payment where the money actually came
// from: the owner's wallet by default (client decision), or the operational cash
// book when the payment was funded from there.
func (s *Store) PostPayrollPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, amount int64,
	paidOn time.Time, fundingSource, employeeName, reference string, actor Actor) error {
	paidOn = dayKey(paidOn)
	desc := fmt.Sprintf("Gaji %s — %s", strings.TrimSpace(employeeName), paidOn.Format("Jan 2006"))
	if strings.TrimSpace(reference) != "" {
		desc += " (" + strings.TrimSpace(reference) + ")"
	}

	if fundingSource == "operational" {
		catID, err := categoryID(ctx, q, tenantID, "operational", "out", "Gaji Karyawan")
		if err != nil {
			return err
		}
		return s.postInTx(ctx, q, tenantID, actor, TrxInput{
			TrxDate: paidOn, Direction: "out", CategoryID: catID, Amount: amount,
			Description: desc, RefType: "payroll", RefID: &paymentID,
		}, "")
	}

	// Owner-funded: the expense belongs to the private book.
	catID, err := categoryID(ctx, q, tenantID, "owner", "out", "Gaji Karyawan")
	if err != nil {
		return err
	}
	return s.postInTx(ctx, q, tenantID, actor, TrxInput{
		TrxDate: paidOn, CategoryID: catID, Amount: amount,
		Description: desc, RefType: "payroll", RefID: &paymentID,
	}, "personal_expense")
}

// VoidPayrollPaymentInTx cancels the booked expense when a payment is removed.
func (s *Store) VoidPayrollPaymentInTx(ctx context.Context, q db.Querier, tenantID, paymentID int64, reason string) error {
	return s.voidInTx(ctx, q, tenantID, "payroll", paymentID, reason)
}

// ------------------------------------------------------------------ claims

// PostClaimPayoutInTx reimburses an approved claim from operational cash. A claim is
// paid the day it is approved (client decision, 3 Oct 2026), so it no longer waits for
// a payroll run and never appears on a payslip.
func (s *Store) PostClaimPayoutInTx(ctx context.Context, q db.Querier, tenantID, claimID int64, amount int64,
	paidAt time.Time, employeeName, description string, actor Actor) error {
	catID, err := categoryID(ctx, q, tenantID, "operational", "out", "Reimbursement")
	if err != nil {
		return err
	}
	desc := "Reimbursement klaim"
	if strings.TrimSpace(employeeName) != "" {
		desc += " — " + strings.TrimSpace(employeeName)
	}
	if strings.TrimSpace(description) != "" {
		desc += " (" + strings.TrimSpace(description) + ")"
	}

	return s.postInTx(ctx, q, tenantID, actor, TrxInput{
		TrxDate:     dayKey(paidAt),
		Direction:   "out",
		CategoryID:  catID,
		Amount:      amount,
		Description: desc,
		RefType:     "claim",
		RefID:       &claimID,
	}, "")
}

// VoidClaimPayoutInTx removes the cash-out when a reimbursement is reversed.
func (s *Store) VoidClaimPayoutInTx(ctx context.Context, q db.Querier, tenantID, claimID int64, reason string) error {
	return s.voidInTx(ctx, q, tenantID, "claim", claimID, reason)
}

// CashTransactionIDForRef returns the live operational cash row produced by a source
// document, so the document can store the link and be traceable from both sides.
func (s *Store) CashTransactionIDForRef(ctx context.Context, q db.Querier, tenantID int64,
	refType string, refID int64) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, `
		SELECT id FROM cash_transactions
		WHERE ref_type = $1 AND ref_id = $2 AND voided_at IS NULL
		ORDER BY id DESC LIMIT 1`, refType, refID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// ------------------------------------------------------------------ commissions

// PostFeePayoutInTx books a commission payout as cash out of the operational book.
// Fees are a separate payment from payroll (client decision, 3 Oct 2026), so they
// leave the operational cash rather than being added to a salary.
func (s *Store) PostFeePayoutInTx(ctx context.Context, q db.Querier, tenantID, payoutID int64, amount int64,
	paidAt time.Time, employeeName, reference string, actor Actor) error {
	catID, err := categoryID(ctx, q, tenantID, "operational", "out", "Fee Teknisi & Sales")
	if err != nil {
		return err
	}
	desc := "Pencairan fee"
	if strings.TrimSpace(employeeName) != "" {
		desc += " — " + strings.TrimSpace(employeeName)
	}
	if strings.TrimSpace(reference) != "" {
		desc += " (" + strings.TrimSpace(reference) + ")"
	}

	return s.postInTx(ctx, q, tenantID, actor, TrxInput{
		TrxDate:     dayKey(paidAt),
		Direction:   "out",
		CategoryID:  catID,
		Amount:      amount,
		Description: desc,
		RefType:     "fee_payout",
		RefID:       &payoutID,
	}, "")
}

// VoidFeePayoutInTx removes the cash-out when a payout is reversed.
func (s *Store) VoidFeePayoutInTx(ctx context.Context, q db.Querier, tenantID, payoutID int64, reason string) error {
	return s.voidInTx(ctx, q, tenantID, "fee_payout", payoutID, reason)
}
