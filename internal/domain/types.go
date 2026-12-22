// Package domain holds batches, release requirements, deviations and
// decisions, and the rules of the release. It knows nothing about HTTP.
package domain

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/platform/store"
)

// Rules of a release. A batch gets a copy when it is registered, so that a
// change of the product does not loosen a batch that is on hold.
type Rules struct {
	Approvals   int64 `json:"approvals"`     // people who sign a release, 1 or 2
	HoldHours   int64 `json:"hold_hours"`    // shortest time on hold after production
	MinLifeDays int64 `json:"min_life_days"` // shelf life left at release
	Conditional bool  `json:"conditional"`   // may leave before late evidence is in
}

// Product is something that is made in batches.
type Product struct {
	store.Meta
	Code      string `json:"code"`
	Name      string `json:"name"`
	Unit      string `json:"unit"`
	ShelfDays int64  `json:"shelf_days"` // 0 = does not expire
	Rules     Rules  `json:"rules"`
	Active    bool   `json:"active"`
}

// Label is the code and name together.
func (p Product) Label() string { return p.Code + " " + p.Name }

// Kinds of requirement.
const (
	KindConfirm  = "confirm"  // somebody checked it: meets or not
	KindNumber   = "number"   // a value with limits
	KindDocument = "document" // a record with its number or file: meets or not
)

// KindLabel is the wording shown to people.
func KindLabel(k string) string {
	switch k {
	case KindConfirm:
		return "Check"
	case KindNumber:
		return "Value"
	case KindDocument:
		return "Document"
	}
	return k
}

// Requirement is one point that must be fulfilled before the release.
type Requirement struct {
	Title    string  `json:"title"`
	Kind     string  `json:"kind"`
	Unit     string  `json:"unit"`
	HasMin   bool    `json:"has_min"`
	Min      float64 `json:"min"`
	HasMax   bool    `json:"has_max"`
	Max      float64 `json:"max"`
	NeedFile bool    `json:"need_file"`
	Late     bool    `json:"late"` // may follow after a conditional release
}

// Text describes what is expected.
func (r Requirement) Text() string {
	out := ""
	switch {
	case r.Kind == KindDocument && r.NeedFile:
		out = "file needed"
	case r.Kind != KindNumber:
	case r.HasMin && r.HasMax:
		out = Number(r.Min) + " to " + Number(r.Max)
	case r.HasMin:
		out = "at least " + Number(r.Min)
	case r.HasMax:
		out = "at most " + Number(r.Max)
	}
	if out != "" && r.Kind == KindNumber {
		out += " " + r.Unit
	}
	return strings.TrimSpace(out)
}

// KindText is the readable kind.
func (r Requirement) KindText() string { return KindLabel(r.Kind) }

// PlanItem is a requirement in the release plan of a product.
type PlanItem struct {
	store.Meta
	ProductID   int64       `json:"product_id"`
	Requirement Requirement `json:"requirement"`
}

// States of a requirement of a batch.
const (
	CheckOpen     = "open"
	CheckPassed   = "passed"
	CheckFailed   = "failed"   // a deviation decides
	CheckAccepted = "accepted" // failed, but accepted by quality
	CheckNA       = "na"       // does not apply to this batch
)

// Check is a requirement of one batch with its evidence.
type Check struct {
	store.Meta
	BatchID     int64       `json:"batch_id"`
	Requirement Requirement `json:"requirement"`
	Status      string      `json:"status"`
	Value       float64     `json:"value"`
	Reference   string      `json:"reference"` // number of the record
	Note        string      `json:"note"`
	By          string      `json:"by"`
	At          time.Time   `json:"at"`
	DeviationID int64       `json:"deviation_id"`
}

// Settled reports whether the requirement no longer stops a release.
func (c Check) Settled() bool {
	return c.Status == CheckPassed || c.Status == CheckAccepted || c.Status == CheckNA
}

// ValueText prints the evidence.
func (c Check) ValueText() string {
	var out []string
	if c.Requirement.Kind == KindNumber && c.Status != CheckOpen && c.Status != CheckNA {
		out = append(out, strings.TrimSpace(Number(c.Value)+" "+c.Requirement.Unit))
	}
	for _, t := range []string{c.Reference, c.Note} {
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, ", ")
}

// Batch states.
//
//	hold        -> released, conditional, rejected
//	conditional -> released, blocked
//	released    -> blocked
//	blocked     -> released, conditional, rejected
//	rejected    -> hold, as long as the product still exists
const (
	StatusHold        = "hold"
	StatusConditional = "conditional"
	StatusReleased    = "released"
	StatusBlocked     = "blocked"
	StatusRejected    = "rejected"
)

// Statuses lists them in order.
var Statuses = []string{StatusHold, StatusConditional, StatusReleased, StatusBlocked, StatusRejected}

// StatusLabel is the wording shown to people.
func StatusLabel(s string) string {
	switch s {
	case StatusHold:
		return "On hold"
	case StatusConditional:
		return "Conditionally released"
	case StatusReleased:
		return "Released"
	case StatusBlocked:
		return "Blocked"
	case StatusRejected:
		return "Rejected"
	}
	return s
}

// Condition limits a conditional release.
type Condition struct {
	Text      string    `json:"text"`
	Due       time.Time `json:"due"`       // the last day it is valid
	Recipient string    `json:"recipient"` // only to this one, "" = everybody
}

// Batch is a lot, or a part of one, that has one common status.
type Batch struct {
	store.Meta
	ProductID  int64     `json:"product_id"`
	Lot        string    `json:"lot"`
	ParentID   int64     `json:"parent_id"` // split off from this one
	Quantity   float64   `json:"quantity"`  // belongs to this batch now
	Original   float64   `json:"original"`  // as registered, before splits
	MadeAt     time.Time `json:"made_at"`
	Expires    time.Time `json:"expires"` // last day of the shelf life
	Order      string    `json:"order"`
	Location   string    `json:"location"`
	Rules      Rules     `json:"rules"`
	Status     string    `json:"status"`
	Since      time.Time `json:"since"` // of the status
	Condition  Condition `json:"condition"`
	RegBy      string    `json:"reg_by"`
	ReleasedAt time.Time `json:"released_at"` // first full or conditional release
	Disposal   string    `json:"disposal"`    // what happened to a rejected batch
	DisposalID string    `json:"disposal_id"` // record of it
	DisposedBy string    `json:"disposed_by"`
	DisposedAt time.Time `json:"disposed_at"`
}

// Number is the code on the label.
func (b Batch) Number() string { return fmt.Sprintf("B%06d", b.ID) }

// StatusText is the readable status.
func (b Batch) StatusText() string { return StatusLabel(b.Status) }

// HoldUntil is the end of the shortest hold.
func (b Batch) HoldUntil() time.Time {
	return b.MadeAt.Add(time.Duration(b.Rules.HoldHours) * time.Hour)
}

// Expired reports whether the shelf life has ended.
func (b Batch) Expired() bool { return over(b.Expires) }

// ConditionOver reports whether a conditional release has run out.
func (b Batch) ConditionOver() bool {
	return b.Status == StatusConditional && over(b.Condition.Due)
}

// over reports whether the whole day has passed.
func over(last time.Time) bool {
	return !last.IsZero() && !time.Now().Before(last.Local().AddDate(0, 0, 1))
}

// Working reports whether evidence and deviations can still change.
func (b Batch) Working() bool {
	return b.Status == StatusHold || b.Status == StatusBlocked || b.Status == StatusConditional
}

// Disposals are the ways to handle a rejected batch.
var Disposals = []string{"Scrapped", "Reworked as a new batch", "Returned to supplier", "Sold as a lower grade"}

// Severities of a deviation, the mildest first.
var Severities = []string{"minor", "major", "critical"}

// Outcomes of a deviation.
const (
	OutcomeNone     = "no impact"
	OutcomeAccepted = "accepted"
	OutcomeBad      = "not acceptable"
	OutcomeEntry    = "wrong entry" // set when the failed evidence is corrected
)

// Deviation is something that went wrong with a batch.
type Deviation struct {
	store.Meta
	BatchID    int64     `json:"batch_id"`
	CheckID    int64     `json:"check_id"` // 0 = not from a requirement
	Severity   string    `json:"severity"`
	Title      string    `json:"title"`
	Detail     string    `json:"detail"`
	RaisedBy   string    `json:"raised_by"`
	Outcome    string    `json:"outcome"` // "" = open
	Assessment string    `json:"assessment"`
	ClosedBy   string    `json:"closed_by"`
	ClosedAt   time.Time `json:"closed_at"`
	CopyOf     int64     `json:"copy_of"` // same event on the batch it was split from
}

// Number is the deviation number.
func (d Deviation) Number() string { return fmt.Sprintf("DEV-%06d", d.ID) }

// Open reports whether quality still has to assess it.
func (d Deviation) Open() bool { return d.Outcome == "" }

// Kinds of decision.
const (
	DecideRelease     = "release"
	DecideConditional = "conditional release"
	DecideReject      = "rejection"
	DecideBlock       = "block"
	DecideReopen      = "back to hold"
)

// Decision states.
const (
	DecisionProposed = "proposed" // waits for the second signature
	DecisionDone     = "done"
	DecisionDropped  = "dropped"
)

// Decision is one signed decision about a batch. Decisions are never changed
// after they are done.
type Decision struct {
	store.Meta
	BatchID   int64     `json:"batch_id"`
	Kind      string    `json:"kind"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	Condition Condition `json:"condition"`
	By        string    `json:"by"`
	Second    string    `json:"second"`
	DoneAt    time.Time `json:"done_at"`
	Dropped   string    `json:"dropped"` // why it was dropped
}

// Shipment is a quantity that left.
type Shipment struct {
	store.Meta
	BatchID   int64   `json:"batch_id"`
	Quantity  float64 `json:"quantity"`
	Recipient string  `json:"recipient"`
	Reference string  `json:"reference"` // delivery note
	By        string  `json:"by"`
	Returned  float64 `json:"returned"`
}

// Document is a file that proves something.
type Document struct {
	store.Meta
	BatchID     int64  `json:"batch_id"`
	CheckID     int64  `json:"check_id"`
	DeviationID int64  `json:"deviation_id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	SHA         string `json:"sha"`
	Size        int    `json:"size"`
	By          string `json:"by"`
	Cleared     bool   `json:"cleared"` // belonged to evidence that was cleared
}

// Settings are common to all products. There is one record.
type Settings struct {
	store.Meta
	Company    string `json:"company"`
	Address    string `json:"address"`
	WarnDays   int64  `json:"warn_days"`   // a batch waits too long after this
	ExpiryDays int64  `json:"expiry_days"` // warn about stock that expires soon
	Statement  string `json:"statement"`   // on the release certificate
	Password   bool   `json:"password"`    // ask for the password at a decision
}

func defaults() Settings {
	return Settings{WarnDays: 5, ExpiryDays: 30, Password: true, Statement: "The batch was assessed against its release requirements and is released for sale."}
}

// Number prints a value without needless zeros.
func Number(v float64) string {
	r := math.Round(v*1e6) / 1e6
	if math.IsInf(r, 0) || math.IsNaN(r) {
		r = v
	}
	return strconv.FormatFloat(r+0, 'f', -1, 64)
}

// tidy removes binary noise from quantities, which have at most three decimals.
func tidy(v float64) float64 { return math.Round(v*1000)/1000 + 0 }

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
