package localapi

import (
	"sync"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

type ModelStatus string

const (
	ModelStatusUnverified             ModelStatus = "unverified"
	ModelStatusAvailable              ModelStatus = "available"
	ModelStatusTemporarilyUnavailable ModelStatus = "temporarily_unavailable"
	ModelStatusPermissionDenied       ModelStatus = "permission_denied"
	ModelStatusRateLimited            ModelStatus = "rate_limited"
	ModelStatusRetired                ModelStatus = "retired"
	ModelStatusHidden                 ModelStatus = "hidden"
)

const (
	rateLimitCooldown = 60 * time.Second
	transientCooldown = 30 * time.Second
)

// ModelRecord tracks per-account model metadata and live availability state.
type ModelRecord struct {
	ID              string                 `json:"id"`
	DisplayName     string                 `json:"display_name"`
	OwnedBy         string                 `json:"owned_by"`
	AccountID       string                 `json:"account_id"`
	Capabilities    core.ModelCapabilities `json:"capabilities"`
	Status          ModelStatus            `json:"status"`
	LastRefreshedMs int64                  `json:"last_refreshed_ms"`
	LastSuccessMs   int64                  `json:"last_success_ms,omitempty"`
	LastError       string                 `json:"last_error,omitempty"`
	Hidden          bool                   `json:"hidden"`
	CooldownUntilMs int64                  `json:"cooldown_until_ms,omitempty"`
}

// modelRegistry tracks per-account model availability without ever issuing
// background probe calls against upstream models.
type modelRegistry struct {
	mu       sync.RWMutex
	byAcct   map[string]map[string]*ModelRecord
	order    map[string][]string
	onChange func(accountID string, models []ModelRecord)
}

func newModelRegistry(onChange func(accountID string, models []ModelRecord)) *modelRegistry {
	return &modelRegistry{
		byAcct:   make(map[string]map[string]*ModelRecord),
		order:    make(map[string][]string),
		onChange: onChange,
	}
}

// SyncCatalog updates an account's model catalog from a real catalog refresh.
// Previously available or hidden flags are preserved; models missing from the
// refreshed catalog are transitioned to retired (not permanently blocked by
// name heuristics).
func (r *modelRegistry) SyncCatalog(accountID string, catalog []core.ModelInfo, now time.Time) []ModelRecord {
	nowMs := now.UnixMilli()
	r.mu.Lock()
	existing := r.byAcct[accountID]
	if existing == nil {
		existing = make(map[string]*ModelRecord)
		r.byAcct[accountID] = existing
	}
	seen := make(map[string]bool, len(catalog))
	nextOrder := make([]string, 0, len(catalog))
	for _, info := range catalog {
		if info.ID == "" || seen[info.ID] {
			continue
		}
		seen[info.ID] = true
		nextOrder = append(nextOrder, info.ID)
		displayName := info.DisplayName
		if displayName == "" {
			displayName = info.ID
		}
		caps := info.Capabilities
		if info.SupportsTools && !caps.Tools {
			caps.Tools = true
		}
		if rec, ok := existing[info.ID]; ok {
			rec.DisplayName = displayName
			rec.OwnedBy = info.OwnedBy
			rec.Capabilities = caps
			rec.LastRefreshedMs = nowMs
			switch rec.Status {
			case ModelStatusRetired, ModelStatusPermissionDenied, ModelStatusTemporarilyUnavailable, ModelStatusRateLimited:
				if rec.LastSuccessMs > 0 {
					rec.Status = ModelStatusAvailable
				} else {
					rec.Status = ModelStatusUnverified
				}
				rec.LastError = ""
				rec.CooldownUntilMs = 0
			}
			if rec.Hidden {
				rec.Status = ModelStatusHidden
			}
		} else {
			existing[info.ID] = &ModelRecord{
				ID:              info.ID,
				DisplayName:     displayName,
				OwnedBy:         info.OwnedBy,
				AccountID:       accountID,
				Capabilities:    caps,
				Status:          ModelStatusUnverified,
				LastRefreshedMs: nowMs,
			}
		}
	}
	// Mark models that disappeared from the catalog as retired, preserving order tail.
	for _, id := range r.order[accountID] {
		if !seen[id] {
			if rec := existing[id]; rec != nil {
				rec.Status = ModelStatusRetired
				rec.LastRefreshedMs = nowMs
				nextOrder = append(nextOrder, id)
			}
		}
	}
	r.order[accountID] = nextOrder
	snapshot := r.listLocked(accountID, now)
	r.mu.Unlock()
	r.notify(accountID, snapshot)
	return snapshot
}

// RecordSuccess transitions the model to available and clears transient failures.
func (r *modelRegistry) RecordSuccess(accountID, modelID string, now time.Time) {
	nowMs := now.UnixMilli()
	r.mu.Lock()
	rec := r.getLocked(accountID, modelID)
	if rec == nil {
		r.mu.Unlock()
		return
	}
	rec.LastSuccessMs = nowMs
	rec.LastError = ""
	rec.CooldownUntilMs = 0
	if !rec.Hidden {
		rec.Status = ModelStatusAvailable
	}
	snapshot := r.listLocked(accountID, now)
	r.mu.Unlock()
	r.notify(accountID, snapshot)
}

// RecordFailure updates only the targeted model's availability state according
// to error category without marking transient errors as permanently unavailable.
func (r *modelRegistry) RecordFailure(accountID, modelID string, status ModelStatus, errCode string, now time.Time) {
	r.mu.Lock()
	rec := r.getLocked(accountID, modelID)
	if rec == nil {
		r.mu.Unlock()
		return
	}
	rec.LastError = errCode
	if !rec.Hidden {
		rec.Status = status
	}
	switch status {
	case ModelStatusRateLimited:
		rec.CooldownUntilMs = now.Add(rateLimitCooldown).UnixMilli()
	case ModelStatusTemporarilyUnavailable:
		rec.CooldownUntilMs = now.Add(transientCooldown).UnixMilli()
	default:
		rec.CooldownUntilMs = 0
	}
	snapshot := r.listLocked(accountID, now)
	r.mu.Unlock()
	r.notify(accountID, snapshot)
}

func (r *modelRegistry) SetHidden(accountID, modelID string, hidden bool, now time.Time) bool {
	r.mu.Lock()
	rec := r.getLocked(accountID, modelID)
	if rec == nil {
		r.mu.Unlock()
		return false
	}
	rec.Hidden = hidden
	if hidden && rec.Status != ModelStatusRetired {
		rec.Status = ModelStatusHidden
	} else if rec.Status == ModelStatusHidden {
		rec.LastError = ""
		rec.CooldownUntilMs = 0
		if rec.LastSuccessMs > 0 {
			rec.Status = ModelStatusAvailable
		} else {
			rec.Status = ModelStatusUnverified
		}
	}
	snapshot := r.listLocked(accountID, now)
	r.mu.Unlock()
	r.notify(accountID, snapshot)
	return true
}

// ResetStates clears transient errors, permission denials, cooldowns, and hidden
// flags for an account's active (non-retired) models.
func (r *modelRegistry) ResetStates(accountID string, includeHidden bool, now time.Time) []ModelRecord {
	r.mu.Lock()
	if records := r.byAcct[accountID]; records != nil {
		for _, rec := range records {
			if rec.Status == ModelStatusRetired {
				continue
			}
			rec.LastError = ""
			rec.CooldownUntilMs = 0
			if includeHidden {
				rec.Hidden = false
			}
			if rec.Hidden {
				rec.Status = ModelStatusHidden
			} else if rec.LastSuccessMs > 0 {
				rec.Status = ModelStatusAvailable
			} else {
				rec.Status = ModelStatusUnverified
			}
		}
	}
	snapshot := r.listLocked(accountID, now)
	r.mu.Unlock()
	r.notify(accountID, snapshot)
	return snapshot
}

// ClearAccount removes all cached model records for an account (e.g. on delete).
func (r *modelRegistry) ClearAccount(accountID string) {
	r.mu.Lock()
	delete(r.byAcct, accountID)
	delete(r.order, accountID)
	r.mu.Unlock()
}

func (r *modelRegistry) IsHidden(accountID, modelID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if rec := r.getLocked(accountID, modelID); rec != nil {
		return rec.Hidden
	}
	return false
}

func (r *modelRegistry) List(accountID string, now time.Time) []ModelRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listLocked(accountID, now)
}

func (r *modelRegistry) getLocked(accountID, modelID string) *ModelRecord {
	if records := r.byAcct[accountID]; records != nil {
		return records[modelID]
	}
	return nil
}

func (r *modelRegistry) listLocked(accountID string, now time.Time) []ModelRecord {
	records := r.byAcct[accountID]
	order := r.order[accountID]
	if len(records) == 0 {
		return []ModelRecord{}
	}
	nowMs := now.UnixMilli()
	out := make([]ModelRecord, 0, len(order))
	for _, id := range order {
		rec := records[id]
		if rec == nil {
			continue
		}
		copyRec := *rec
		// Auto-recover expired transient cooldowns on read so temporary limits never stick forever.
		if !copyRec.Hidden &&
			(copyRec.Status == ModelStatusRateLimited || copyRec.Status == ModelStatusTemporarilyUnavailable) &&
			copyRec.CooldownUntilMs > 0 && nowMs >= copyRec.CooldownUntilMs {
			if copyRec.LastSuccessMs > 0 {
				copyRec.Status = ModelStatusAvailable
			} else {
				copyRec.Status = ModelStatusUnverified
			}
			copyRec.CooldownUntilMs = 0
			copyRec.LastError = ""
		}
		out = append(out, copyRec)
	}
	return out
}

func (r *modelRegistry) notify(accountID string, snapshot []ModelRecord) {
	if r.onChange != nil {
		r.onChange(accountID, snapshot)
	}
}
