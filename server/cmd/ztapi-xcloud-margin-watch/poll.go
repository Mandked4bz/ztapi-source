package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type pollOps struct {
	anyRegistered  func(credential string, ids []string) (bool, error)
	match          func(string, int, string, string) (bool, error)
	zeroErrorState func(string, int, string, string) (model.XcloudZeroErrorState, error)
	record         func(debit) error
	observe        func(string, int, string, time.Time) error
}

type wireRow struct {
	row       object
	ambiguous bool
}

var errQuarantineStorage = errors.New("cannot persist route quarantine; stop and review the state volume")

const supplierLogTypeError = 5
const supplierLogTypeConsume = 2

func isSupplierZeroQuotaErrorRow(row object, kind int, quota int64) bool {
	if quota != 0 {
		return false
	}
	if kind == supplierLogTypeError {
		return true
	}
	if kind != supplierLogTypeConsume {
		return false
	}
	// Xcloud /v1/responses records failed streams (response.failed) as type=2,
	// quota=0 with stream_status.status="error" / response_status="failed".
	var other object
	raw := row["other"]
	if str, ok := field[string](row, "other"); ok {
		raw = []byte(str)
	}
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || common.Unmarshal(raw, &other) != nil {
		return false
	}
	streamStatus, ok := field[object](other, "stream_status")
	if !ok {
		return false
	}
	status, _ := field[string](streamStatus, "status")
	respStatus, _ := field[string](streamStatus, "response_status")
	return status == "error" || respStatus == "failed"
}

// Check every visible gateway ID against the model registry before filtering by
// model name. A changed label must not hide a revision of a registered request.
func indexWires(rows []object) (map[string][]wireRow, error) {
	index := map[string][]wireRow{}
	for _, row := range rows {
		if len(row) == 0 {
			return nil, errResponse
		}
		id, _ := field[string](row, "request_id")
		var other object
		raw := row["other"]
		if str, ok := field[string](row, "other"); ok {
			raw = []byte(str)
		}
		ambiguous := false
		if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			ambiguous = common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.Unmarshal(raw, &other) != nil
		}
		alt, _ := field[string](other, "request_id")
		conflict := ambiguous || id != "" && alt != "" && id != alt
		if idPattern.MatchString(id) {
			index[id] = append(index[id], wireRow{row, conflict})
		}
		if alt != id && idPattern.MatchString(alt) {
			index[alt] = append(index[alt], wireRow{row, conflict})
		}
		if id == "" && alt == "" {
			// Unidentifiable rows cannot close a pending attempt. Reject a changed
			// envelope masquerading as a list of logs rather than renew on garbage.
			_, validType := field[int](row, "type")
			if !validType {
				return nil, errResponse
			}
		}
	}
	return index, nil
}

func pollVisible(ctx context.Context, c *http.Client, key string, b cashBasis, dir string, at time.Time, ops pollOps) (report, error) {
	var result report
	if at.Unix() < b.From || at.Unix() >= b.Until || !b.valid(key) {
		return result, errors.New("current funding basis not verified")
	}
	s, e := os.Stat(dir)
	if e != nil || !s.IsDir() {
		return result, errors.New("persistent monitor state directory unavailable")
	}
	release, e := lockPoll(filepath.Join(dir, b.KeySHA256+".lock"))
	if e != nil {
		return result, errors.New("poll lock unavailable")
	}
	defer release()
	rows, e := visibleRows(ctx, c, key, b)
	if e != nil {
		return result, e
	}
	index, e := indexWires(rows)
	if e != nil {
		return result, e
	}
	if len(index) > 512 && ops.anyRegistered != nil {
		if e := skipUnregisteredChunks(index, b.KeySHA256, ops.anyRegistered); e != nil {
			return result, errors.New("could not check statement against request registry; no heartbeats renewed")
		}
	}
	var routes []string
	for name, g := range groups {
		if g == b.Group {
			routes = append(routes, name)
		}
	}
	sort.Strings(routes)
	channel := channelFor(b.Group)
	perRoute := map[string][]debit{}
	badRoute := map[string]bool{}
	for id, matches := range index {
		if ctx.Err() != nil {
			return result, errors.New("poll interrupted")
		}
		claimed, _ := field[string](matches[0].row, "model_name")
		order := routes
		if groups[claimed] == b.Group {
			order = []string{claimed}
			for _, src := range routes {
				if src != claimed {
					order = append(order, src)
				}
			}
		}
		var failed []string
		owner := ""
		for _, src := range order {
			ok, err := ops.match(src, channel, b.KeySHA256, id)
			if err != nil {
				failed = append(failed, src)
				continue
			}
			if ok {
				owner = src
				break
			} // Model enforces global uniqueness for this credential + ID.
		}
		if owner == "" {
			if len(failed) > 0 {
				if len(failed) < len(routes) {
					for _, src := range failed {
						badRoute[src] = true
					}
					continue
				}
				// Match may report the same global duplicate for every queried model.
				// Attribute a supplier-row conflict only to the models named by its rows.
				// A heartbeat for a sibling still says nothing about that sibling's costs.
				identified := false
				for _, m := range matches {
					src, _ := field[string](m.row, "model_name")
					if groups[src] == b.Group {
						badRoute[src] = true
						identified = true
					}
				}
				if !identified {
					return result, errors.New("registry error on unattributable visible row; poll withheld")
				}
			}
			continue // Unregistered receipts never close a local pending dispatch.
		}
		var positive debit
		valid := true
		for _, match := range matches {
			row := match.row
			name, _ := field[string](row, "model_name")
			group, _ := field[string](row, "group")
			kind, kindOK := field[int](row, "type")
			q, quotaOK := field[int64](row, "quota")
			ts, tsOK := field[int64](row, "created_at")
			if match.ambiguous || name != owner || group != b.Group || !kindOK || !quotaOK || !tsOK || ts < b.From || ts >= b.Until {
				valid = false
				break
			}
			if isSupplierZeroQuotaErrorRow(row, kind, q) {
				continue
			}
			if kind != supplierLogTypeConsume || q <= 0 || positive.cash > 0 {
				valid = false
				break
			}
			positive = makeDebit(b, id, owner, ts, q)
			if raw, err := common.Marshal(row); err == nil {
				positive.usage, _ = model.ParseXcloudCollectedUsage(raw, positive.sampleDebit())
			}
		}
		if !valid {
			badRoute[owner] = true
			continue
		}
		if positive.cash > 0 {
			// One actual debit can arrive alongside earlier zero-charge error rows.
			perRoute[owner] = append(perRoute[owner], positive)
			continue
		}
		if ops.zeroErrorState != nil {
			state, err := ops.zeroErrorState(owner, channel, b.KeySHA256, id)
			if err == nil && (state == model.XcloudZeroErrorPending || state == model.XcloudZeroErrorReviewed) {
				continue
			}
		}
		badRoute[owner] = true
	}
	for _, source := range routes {
		marker := filepath.Join(dir, b.KeySHA256+"-"+source+".blocked")
		if _, e := os.Lstat(marker); !os.IsNotExist(e) {
			result.Blocked = append(result.Blocked, source)
			continue
		}
		bad := badRoute[source]
		if !bad {
			for _, f := range perRoute[source] {
				if ctx.Err() != nil {
					return result, errors.New("poll interrupted")
				}
				if ops.record(f) != nil {
					bad = true
					break
				}
				result.Recorded++
			}
		}
		if bad {
			result.Blocked = append(result.Blocked, source)
			result.Unresolved++
			if e := latch(marker); e != nil {
				return result, e
			}
			continue
		}
		if ctx.Err() != nil {
			return result, errors.New("poll interrupted")
		}
		if ops.observe(source, channel, b.KeySHA256, at) != nil {
			result.Blocked = append(result.Blocked, source)
			continue
		}
		result.Healthy++
	}
	if len(result.Blocked) > 0 {
		return result, errors.New("not all credential health heartbeats renewed")
	}
	return result, nil
}

// Never filter by the supplier's model label. A chunk containing even one known
// wire ID still goes through the full ownership, duplicate and debit checks.
func skipUnregisteredChunks(index map[string][]wireRow, credential string, exists func(string, []string) (bool, error)) error {
	ids := make([]string, 0, len(index))
	for id := range index {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for start := 0; start < len(ids); start += 64 {
		chunk := ids[start:min(start+64, len(ids))]
		present, err := exists(credential, chunk)
		if err != nil {
			return err
		}
		if !present {
			for _, id := range chunk {
				delete(index, id)
			}
		}
	}
	return nil
}

func latch(path string) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		return nil
	}
	if e != nil {
		return errQuarantineStorage
	}
	_, e = f.WriteString("review matched receipt or registry conflict before restarting this route\n")
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil || ce != nil {
		return errQuarantineStorage
	}
	return nil
}
