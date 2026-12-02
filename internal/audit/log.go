package audit

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/list_actions.sql
	listActionsSQL string
	//go:embed queries/count_actions.sql
	countActionsSQL string
	//go:embed queries/list_actions_before.sql
	listActionsBeforeSQL string
	//go:embed queries/account_actions.sql
	accountActionsSQL string
	//go:embed queries/count_account_actions.sql
	countAccountActionsSQL string
	//go:embed queries/action_effects.sql
	actionEffectsSQL string
	//go:embed queries/action_subjects.sql
	actionSubjectsSQL string
	//go:embed queries/list_effects.sql
	listEffectsSQL string
	//go:embed queries/list_effects_after.sql
	listEffectsAfterSQL string
	//go:embed queries/count_effects.sql
	countEffectsSQL string
)

// ErrNoAction is returned for the effects of an action that was never recorded.
var ErrNoAction = errors.New("audit: no such action")

// entryEffects is the most effects an Entry carries; the rest are read with
// Effects or EffectsAfter.
const entryEffects = 20

// Log reads the recorded actions. It returns every column, the address,
// session and token included; what a viewer may see is the caller's choice.
type Log struct{ db db.Querier }

// NewLog returns a Log that reads d.
func NewLog(d *db.DB) *Log { return &Log{db: d} }

// Filter picks the actions a list shows. Each zero field matches any.
type Filter struct {
	UserID     int64
	Resource   string
	ResourceID *int64
}

// args are the filter's parameters to the list queries, in order.
func (f Filter) args() []any {
	var user, resource, resourceID any
	if f.UserID != 0 {
		user = f.UserID
	}
	if f.Resource != "" {
		resource = f.Resource
	}
	if f.ResourceID != nil {
		resourceID = *f.ResourceID
	}
	return []any{user, resource, resourceID}
}

// Entry is one recorded action with its effects and subjects. TokenLabel and
// Address are empty when none was kept. Effects holds the first 20 effects,
// oldest first, EffectsCount how many there are in all, and EffectCounts how
// many there are of each name, over all of them. Effects, EffectCounts and
// Subjects are never nil.
type Entry struct {
	ID           int64
	At           time.Time
	UserID       int64
	Via          string
	SessionID    *int64
	TokenID      *int64
	TokenLabel   string
	Address      string
	Action       string
	Resource     string
	ResourceID   int64
	Version      *int64
	Effects      []Effect
	EffectsCount int
	EffectCounts map[string]int
	Subjects     []Subject
}

// Effect is something the system did because of an action. Version is the
// version of its resource it made, or nil when it made none.
type Effect struct {
	ID         int64
	Name       string
	Resource   string
	ResourceID int64
	Version    *int64
}

// EffectFilter picks the effects of one action. ActionID is required; each
// other zero field matches any.
type EffectFilter struct {
	ActionID   int64
	Resource   string
	ResourceID *int64
}

// args are the filter's parameters to the effect queries, in order.
func (f EffectFilter) args() []any {
	var resource, resourceID any
	if f.Resource != "" {
		resource = f.Resource
	}
	if f.ResourceID != nil {
		resourceID = *f.ResourceID
	}
	return []any{f.ActionID, resource, resourceID}
}

// Subject is another user an action was about, with its note.
type Subject struct {
	UserID int64
	Note   string
}

// List returns a page of the actions f picks, newest first, and how many it
// picks in all. The count and the page are separate reads, so an action
// recorded between them can make them disagree, and one recorded between
// pages shifts the next page by one.
func (l *Log) List(ctx context.Context, f Filter, offset, limit int) ([]Entry, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list actions: offset %d and limit %d are out of range", offset, limit)
	}
	args := f.args()
	var total int
	if err := l.db.QueryRowContext(ctx, countActionsSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count actions: %w", err)
	}
	entries, err := l.page(ctx, listActionsSQL, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list actions: %w", err)
	}
	return entries, total, nil
}

// ListBefore returns up to limit of the actions f picks whose ID is below
// beforeID, newest first. A beforeID of 0 starts at the newest.
func (l *Log) ListBefore(ctx context.Context, f Filter, beforeID int64, limit int) ([]Entry, error) {
	if beforeID < 0 || limit < 1 {
		return nil, fmt.Errorf("list actions: before %d and limit %d are out of range", beforeID, limit)
	}
	entries, err := l.page(ctx, listActionsBeforeSQL, append(f.args(), beforeID, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list actions: %w", err)
	}
	return entries, nil
}

// Account returns a page of the actions userID took or is a subject of,
// newest first, and how many there are in all.
func (l *Log) Account(ctx context.Context, userID int64, offset, limit int) ([]Entry, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list account actions: offset %d and limit %d are out of range", offset, limit)
	}
	var total int
	if err := l.db.QueryRowContext(ctx, countAccountActionsSQL, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count account actions: %w", err)
	}
	entries, err := l.page(ctx, accountActionsSQL, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list account actions: %w", err)
	}
	return entries, total, nil
}

// Effects returns a page of the effects f picks, oldest first, and how many it
// picks in all. It returns ErrNoAction when there is no action f.ActionID.
func (l *Log) Effects(ctx context.Context, f EffectFilter, offset, limit int) ([]Effect, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list effects: offset %d and limit %d are out of range", offset, limit)
	}
	args := f.args()
	total, err := l.countEffects(ctx, args)
	if err != nil {
		return nil, 0, err
	}
	effects, err := l.scanEffects(ctx, listEffectsSQL, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list effects of action %d: %w", f.ActionID, err)
	}
	return effects, total, nil
}

// EffectsAfter returns up to limit of the effects f picks whose ID is above
// afterID, oldest first. An afterID of 0 starts at the oldest. It returns
// ErrNoAction when there is no action f.ActionID.
func (l *Log) EffectsAfter(ctx context.Context, f EffectFilter, afterID int64, limit int) ([]Effect, error) {
	if afterID < 0 || limit < 1 {
		return nil, fmt.Errorf("list effects: after %d and limit %d are out of range", afterID, limit)
	}
	args := f.args()
	effects, err := l.scanEffects(ctx, listEffectsAfterSQL, append(args, afterID, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list effects of action %d: %w", f.ActionID, err)
	}
	if len(effects) > 0 {
		return effects, nil
	}
	// An empty page may mean there is no such action.
	if _, err := l.countEffects(ctx, args); err != nil {
		return nil, err
	}
	return effects, nil
}

// countEffects counts the effects that args, an EffectFilter's, pick, or
// returns ErrNoAction when there is no such action.
func (l *Log) countEffects(ctx context.Context, args []any) (int, error) {
	var total int
	err := l.db.QueryRowContext(ctx, countEffectsSQL, args...).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: %d", ErrNoAction, args[0])
	}
	if err != nil {
		return 0, fmt.Errorf("count effects of action %d: %w", args[0], err)
	}
	return total, nil
}

func (l *Log) scanEffects(ctx context.Context, query string, args ...any) ([]Effect, error) {
	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	effects := []Effect{}
	for rows.Next() {
		var e Effect
		if err := rows.Scan(&e.ID, &e.Name, &e.Resource, &e.ResourceID, &e.Version); err != nil {
			return nil, err
		}
		effects = append(effects, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return effects, nil
}

// Resources returns, sorted, every resource an action can act on.
func Resources() []string {
	seen := map[string]bool{}
	for _, r := range actionResources {
		seen[r] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// ActionNames returns, sorted, every action Record accepts.
func ActionNames() []string {
	return slices.Sorted(maps.Keys(actionResources))
}

// page runs query, whose columns are list_actions.sql's, then adds the first
// effects with their counts and the subjects of the whole page with one query
// each.
func (l *Log) page(ctx context.Context, query string, args ...any) ([]Entry, error) {
	entries, err := l.scanEntries(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return entries, nil
	}
	byID := make(map[int64]*Entry, len(entries))
	ids := make([]int64, 0, len(entries))
	for i := range entries {
		byID[entries[i].ID] = &entries[i]
		ids = append(ids, entries[i].ID)
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	if err := l.addEffects(ctx, string(idsJSON), byID); err != nil {
		return nil, fmt.Errorf("effects: %w", err)
	}
	if err := l.addSubjects(ctx, string(idsJSON), byID); err != nil {
		return nil, fmt.Errorf("subjects: %w", err)
	}
	return entries, nil
}

func (l *Log) scanEntries(ctx context.Context, query string, args ...any) ([]Entry, error) {
	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		var (
			e              Entry
			at             int64
			label, address sql.NullString
		)
		if err := rows.Scan(&e.ID, &at, &e.UserID, &e.Via, &e.SessionID, &e.TokenID, &label, &address,
			&e.Action, &e.Resource, &e.ResourceID, &e.Version); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		e.TokenLabel = label.String
		e.Address = address.String
		e.Effects = []Effect{}
		e.EffectCounts = map[string]int{}
		e.Subjects = []Subject{}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func (l *Log) addEffects(ctx context.Context, idsJSON string, byID map[int64]*Entry) error {
	rows, err := l.db.QueryContext(ctx, actionEffectsSQL, idsJSON, entryEffects)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id               int64
			e                Effect
			listed           bool
			total, nameTotal int
		)
		if err := rows.Scan(&id, &e.ID, &e.Name, &e.Resource, &e.ResourceID, &e.Version,
			&listed, &total, &nameTotal); err != nil {
			return err
		}
		entry, ok := byID[id]
		if !ok {
			continue
		}
		entry.EffectsCount = total
		entry.EffectCounts[e.Name] = nameTotal
		if listed {
			entry.Effects = append(entry.Effects, e)
		}
	}
	return rows.Err()
}

func (l *Log) addSubjects(ctx context.Context, idsJSON string, byID map[int64]*Entry) error {
	rows, err := l.db.QueryContext(ctx, actionSubjectsSQL, idsJSON)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var s Subject
		if err := rows.Scan(&id, &s.UserID, &s.Note); err != nil {
			return err
		}
		if entry, ok := byID[id]; ok {
			entry.Subjects = append(entry.Subjects, s)
		}
	}
	return rows.Err()
}
