package qximage

import "errors"

// Failure is populated only from the locked operation, validated receipt and
// failed delivery gate. A missing supplier statement is NOT a zero-cost proof.
type Failure struct {
	Operation, Hold, RequestID, Model string
	Reserved                          int64
}
type Loss struct {
	Failure
	Kind          string
	SupplierQuota int64
}

var ErrConflict = errors.New("image delivery receipt conflict")

type ReleaseTx interface {
	// Must bind all identifiers to the original single attempt. The financial
	// store must serialize by operation and globally enforce request uniqueness.
	LockedFailedHold() (Failure, error)
	Previous() (Loss, bool, error)
	ReleaseAndRecord(loss Loss) error
	RecordLateCost(loss Loss) error
}
type ReleaseStore interface {
	Transaction(operation string, run func(ReleaseTx) error) error
}

// ReleaseFailed accepts a cost only after unique positive supplier matching.
// A late proof can account for loss without crediting the wallet again.
func ReleaseFailed(store ReleaseStore, f Failure, verifiedCost *int64) error {
	if f.Operation == "" || f.Hold == "" || f.RequestID == "" || f.Model == "" || f.Reserved <= 0 {
		return ErrConflict
	}
	loss := Loss{Failure: f, Kind: "upstream_delivery_failed_unconfirmed"}
	if verifiedCost != nil {
		if *verifiedCost <= 0 {
			return ErrConflict
		}
		loss.Kind = "upstream_billed_undelivered"
		loss.SupplierQuota = *verifiedCost
	}
	return store.Transaction(f.Operation, func(tx ReleaseTx) error {
		prev, exists, err := tx.Previous()
		if err != nil {
			return err
		}
		if exists {
			if prev.Failure != f {
				return ErrConflict
			}
			if prev == loss || verifiedCost == nil {
				return nil
			}
			if prev.Kind != "upstream_delivery_failed_unconfirmed" || prev.SupplierQuota != 0 {
				return ErrConflict
			}
			return tx.RecordLateCost(loss)
		}
		locked, err := tx.LockedFailedHold()
		if err != nil || locked != f {
			return ErrConflict
		}
		return tx.ReleaseAndRecord(loss)
	})
}

// Proposed per-SKU breaker: stop on first failure in a cold sample, or
// at 15% failures in the trailing twenty. It never resumes automatically.
func Pause(attempts, failed int) bool {
	return attempts < 0 || attempts > 20 || failed < 0 || failed > attempts || failed > 0 && (attempts < 20 || failed >= 3)
}
