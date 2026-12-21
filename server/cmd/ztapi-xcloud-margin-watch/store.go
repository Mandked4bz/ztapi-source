package main

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"time"
)

func monitorOps(ctx context.Context, db *gorm.DB) pollOps {
	tx := db.WithContext(ctx)
	return pollOps{
		anyRegistered: func(credential string, ids []string) (bool, error) {
			var marker []uint
			err := tx.Table("ztapi_xcloud_sample_requests").Where("credential_sha256 = ? AND wire_id IN ?", credential, ids).
				Limit(1).Pluck("settlement_id", &marker).Error
			return len(marker) != 0, err
		},
		match: func(src string, ch int, cred, id string) (bool, error) {
			return model.XcloudSampleMatch(tx, src, ch, cred, id)
		},
		zeroErrorState: func(src string, ch int, cred, id string) (model.XcloudZeroErrorState, error) {
			return model.XcloudSampleZeroErrorState(tx, src, ch, cred, id)
		},
		record: func(f debit) error {
			return model.RecordXcloudSampleDebitWithUsage(tx, f.sampleDebit(), f.usage)
		},
		observe: func(src string, ch int, cred string, at time.Time) error {
			return model.ObserveXcloudSamplePoll(tx, src, ch, cred, at)
		},
	}
}
