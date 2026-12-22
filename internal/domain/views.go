package domain

import (
	"sort"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/platform/audit"
	"zenvosoft.com/batch-release-approval-app/internal/platform/store"
)

// BatchRow is a batch in a list.
type BatchRow struct {
	Batch    Batch
	Product  Product
	Done     int // requirements settled
	Points   int
	Open     int // open deviations
	Shipped  float64
	Left     float64
	Blockers []string // what stops a full release, for batches in work
	Proposal Decision
}

// Ready reports whether quality can release the batch now.
func (r BatchRow) Ready() bool {
	return r.Batch.Working() && len(r.Blockers) == 0
}

// Age is the time since the status changed.
func (r BatchRow) Age() time.Duration { return time.Since(r.Batch.Since) }

func (s *Service) row(tx *store.Tx, b Batch) (BatchRow, error) {
	r := BatchRow{Batch: b, Shipped: s.shipped(tx, b.ID)}
	r.Left = tidy(b.Quantity - r.Shipped)
	var err error
	if r.Product, err = s.products.Get(tx, b.ProductID); err != nil {
		return r, err
	}
	for _, c := range s.checks.List(tx, func(c Check) bool { return c.BatchID == b.ID }) {
		r.Points++
		if c.Settled() {
			r.Done++
		}
	}
	r.Open = s.deviations.Count(tx, func(d Deviation) bool { return d.BatchID == b.ID && d.Open() })
	if b.Working() {
		r.Blockers = s.points(tx, b, false)
	}
	r.Proposal, _ = s.proposal(tx, b.ID)
	return r, nil
}

// Batches lists batches, newest first. status can also be "ready", "sign",
// "stock" (may leave and something is left) or "" for all.
func (s *Service) Batches(search, status string) ([]BatchRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []BatchRow
	err := s.db.View(func(tx *store.Tx) error {
		list := s.batches.List(tx, nil)
		for i := len(list) - 1; i >= 0; i-- {
			b := list[i]
			special := status == "" || status == "ready" || status == "sign" || status == "stock"
			if !special && b.Status != status {
				continue
			}
			p, err := s.products.Get(tx, b.ProductID)
			if err != nil {
				return err
			}
			if !strings.Contains(strings.ToLower(strings.Join([]string{b.Number(), b.Lot, b.Order, b.Location, p.Label()}, " ")), search) {
				continue
			}
			r, err := s.row(tx, b)
			if err != nil {
				return err
			}
			if status == "ready" && !(r.Ready() && b.Status != StatusBlocked) || status == "sign" && r.Proposal.ID == 0 ||
				status == "stock" && (r.Left <= 0 || s.noShip(b, "") != "") {
				continue
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

// CheckRow is a requirement with its files and deviation.
type CheckRow struct {
	Check     Check
	Documents []Document
	Deviation Deviation
}

// DeviationRow is a deviation with its batch and files.
type DeviationRow struct {
	Deviation Deviation
	Batch     Batch
	Product   Product
	Documents []Document
}

// BatchView is everything shown on a batch page.
type BatchView struct {
	BatchRow
	Parent      Batch
	Parts       []Batch
	Checks      []CheckRow
	Deviations  []DeviationRow
	Decisions   []Decision // newest first
	Shipments   []Shipment
	Returned    float64
	Conditional []string // what stops a conditional release
	Partial     string   // why this person may not decide
	NoShip      string
	Settings    Settings
	History     []audit.Entry
}

// Last is the decision that made the present status.
func (v BatchView) Last() Decision {
	for _, d := range v.Decisions {
		if d.State == DecisionDone {
			return d
		}
	}
	return Decision{}
}

// Recalled reports whether goods of a batch that may not leave are outside.
func (v BatchView) Recalled() bool {
	return (v.Batch.Status == StatusBlocked || v.Batch.Status == StatusRejected) && v.Shipped > v.Returned
}

// Outside is the quantity that has not come back.
func (v BatchView) Outside() float64 { return tidy(v.Shipped - v.Returned) }

// BatchDetail loads a batch page for a person.
func (s *Service) BatchDetail(id int64, actor string) (BatchView, error) {
	var v BatchView
	err := s.db.View(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		if v.BatchRow, err = s.row(tx, b); err != nil {
			return err
		}
		if b.ParentID != 0 {
			if v.Parent, err = s.batches.Get(tx, b.ParentID); err != nil {
				return err
			}
		}
		v.Parts = s.batches.List(tx, func(x Batch) bool { return x.ParentID == id })
		documents := s.documents.List(tx, func(d Document) bool { return d.BatchID == id })
		for _, c := range s.checks.List(tx, func(c Check) bool { return c.BatchID == id }) {
			r := CheckRow{Check: c}
			for _, d := range documents {
				if d.CheckID == c.ID && !d.Cleared {
					r.Documents = append(r.Documents, d)
				}
			}
			if c.DeviationID != 0 {
				if r.Deviation, err = s.deviations.Get(tx, c.DeviationID); err != nil {
					return err
				}
			}
			v.Checks = append(v.Checks, r)
		}
		for _, d := range s.deviations.List(tx, func(d Deviation) bool { return d.BatchID == id }) {
			r := DeviationRow{Deviation: d, Batch: b, Product: v.Product}
			for _, x := range documents {
				if x.DeviationID == d.ID {
					r.Documents = append(r.Documents, x)
				}
			}
			v.Deviations = append(v.Deviations, r)
		}
		decisions := s.decisions.List(tx, func(d Decision) bool { return d.BatchID == id })
		for i := len(decisions) - 1; i >= 0; i-- {
			v.Decisions = append(v.Decisions, decisions[i])
		}
		v.Shipments = s.shipments.List(tx, func(x Shipment) bool { return x.BatchID == id })
		for _, x := range v.Shipments {
			v.Returned = tidy(v.Returned + x.Returned)
		}
		v.Conditional = s.points(tx, b, true)
		v.Partial = s.partial(tx, b, actor)
		v.NoShip = s.noShip(b, "")
		v.Settings = s.rules(tx)
		v.History = s.log.For(tx, "batch", id)
		return nil
	})
	return v, err
}

// FindBatch looks a batch up by product code and lot.
func (s *Service) FindBatch(product, lot string) (Batch, error) {
	var b Batch
	err := s.db.View(func(tx *store.Tx) error {
		p, ok := s.products.First(tx, func(p Product) bool { return same(p.Code, product) })
		if ok {
			b, ok = s.batches.First(tx, func(x Batch) bool { return x.ProductID == p.ID && same(x.Lot, lot) })
		}
		if !ok {
			return store.ErrNotFound
		}
		return nil
	})
	return b, err
}

// CheckDetail loads one requirement with its batch.
func (s *Service) CheckDetail(id int64) (Check, BatchRow, error) {
	var c Check
	var r BatchRow
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if c, err = s.checks.Get(tx, id); err != nil {
			return err
		}
		b, err := s.batches.Get(tx, c.BatchID)
		if err != nil {
			return err
		}
		r, err = s.row(tx, b)
		return err
	})
	return c, r, err
}

// CheckByTitle finds a requirement of a batch for the API.
func (s *Service) CheckByTitle(batchID int64, title string) (Check, error) {
	var c Check
	err := s.db.View(func(tx *store.Tx) error {
		var ok bool
		if c, ok = s.checks.First(tx, func(c Check) bool { return c.BatchID == batchID && same(c.Requirement.Title, title) }); !ok {
			return store.ErrNotFound
		}
		return nil
	})
	return c, err
}

// Deviations lists deviations, newest first. state is "", "open" or "closed".
func (s *Service) Deviations(search, state, severity string) ([]DeviationRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []DeviationRow
	err := s.db.View(func(tx *store.Tx) error {
		list := s.deviations.List(tx, func(d Deviation) bool {
			return (state == "" || d.Open() == (state == "open")) && (severity == "" || d.Severity == severity)
		})
		for i := len(list) - 1; i >= 0; i-- {
			r, err := s.deviationRow(tx, list[i])
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(strings.Join([]string{r.Deviation.Number(), r.Deviation.Title, r.Deviation.Detail, r.Batch.Lot, r.Product.Label()}, " ")), search) {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) deviationRow(tx *store.Tx, d Deviation) (DeviationRow, error) {
	r := DeviationRow{Deviation: d}
	var err error
	if r.Batch, err = s.batches.Get(tx, d.BatchID); err != nil {
		return r, err
	}
	if r.Product, err = s.products.Get(tx, r.Batch.ProductID); err != nil {
		return r, err
	}
	r.Documents = s.documents.List(tx, func(x Document) bool { return x.DeviationID == d.ID })
	return r, nil
}

// DeviationDetail loads a deviation with its history.
func (s *Service) DeviationDetail(id int64) (DeviationRow, []audit.Entry, error) {
	var r DeviationRow
	var history []audit.Entry
	err := s.db.View(func(tx *store.Tx) error {
		d, err := s.deviations.Get(tx, id)
		if err != nil {
			return err
		}
		history = s.log.For(tx, "deviation", id)
		r, err = s.deviationRow(tx, d)
		return err
	})
	return r, history, err
}

// ShipmentRow is a shipment with its batch.
type ShipmentRow struct {
	Shipment Shipment
	Batch    Batch
	Product  Product
}

// Shipments lists what left, newest first.
func (s *Service) Shipments(search string) ([]ShipmentRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []ShipmentRow
	err := s.db.View(func(tx *store.Tx) error {
		list := s.shipments.List(tx, nil)
		for i := len(list) - 1; i >= 0; i-- {
			r := ShipmentRow{Shipment: list[i]}
			var err error
			if r.Batch, err = s.batches.Get(tx, r.Shipment.BatchID); err != nil {
				return err
			}
			if r.Product, err = s.products.Get(tx, r.Batch.ProductID); err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(strings.Join([]string{r.Shipment.Recipient, r.Shipment.Reference, r.Batch.Lot, r.Product.Label()}, " ")), search) {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

// Board is the overview.
type Board struct {
	Hold       int
	Ready      []BatchRow
	Sign       []BatchRow
	Waiting    []BatchRow // on hold for longer than the settings allow
	Conditions []BatchRow // the condition ends soon or has ended
	Outside    []BatchRow // blocked or rejected with goods outside
	Expiring   []BatchRow
	Dispose    []BatchRow // rejected, still here
	Deviations []DeviationRow
	Settings   Settings
}

// Board loads the overview.
func (s *Service) Board() (Board, error) {
	var b Board
	var err error
	if b.Settings, err = s.Settings(); err != nil {
		return b, err
	}
	list, err := s.Batches("", "")
	if err != nil {
		return b, err
	}
	now := time.Now()
	soon := now.AddDate(0, 0, int(b.Settings.ExpiryDays))
	for i := len(list) - 1; i >= 0; i-- { // oldest first
		r := list[i]
		x := r.Batch
		if x.Status == StatusHold {
			b.Hold++
			if r.Proposal.ID == 0 && r.Ready() {
				b.Ready = append(b.Ready, r)
			} else if r.Proposal.ID == 0 && now.Sub(x.Since) > time.Duration(b.Settings.WarnDays)*24*time.Hour {
				b.Waiting = append(b.Waiting, r)
			}
		}
		if r.Proposal.ID != 0 {
			b.Sign = append(b.Sign, r)
		}
		if x.Status == StatusConditional && x.Condition.Due.Before(now.AddDate(0, 0, 7)) {
			b.Conditions = append(b.Conditions, r)
		}
		if (x.Status == StatusBlocked || x.Status == StatusRejected) && r.Shipped > 0 {
			b.Outside = append(b.Outside, r)
		}
		if x.Status != StatusRejected && r.Left > 0 && !x.Expires.IsZero() && x.Expires.Before(soon) {
			b.Expiring = append(b.Expiring, r)
		}
		if x.Status == StatusRejected && x.Disposal == "" {
			b.Dispose = append(b.Dispose, r)
		}
	}
	b.Deviations, err = s.Deviations("", "open", "")
	return b, err
}

// ProductFigures are the figures of one product in a report.
type ProductFigures struct {
	Product  Product
	Released int
	Rejected int
	First    int // released without any deviation
	Average  time.Duration
	Longest  time.Duration
	RejQty   float64

	total time.Duration
	timed int
}

// FirstRate is the share of batches released without a deviation.
//
//	first = released without a deviation / (released + rejected) x 100
func (f ProductFigures) FirstRate() float64 {
	if f.Released+f.Rejected == 0 {
		return 0
	}
	return float64(f.First) / float64(f.Released+f.Rejected) * 100
}

// Report covers a period [from, to).
type Report struct {
	Registered  int
	Released    int
	Conditional int
	Rejected    int
	Blocked     int
	Median      time.Duration
	Products    []ProductFigures
	Deviations  map[string]int // by severity
	Causes      []Cause
}

// Cause counts deviations with the same title.
type Cause struct {
	Title string
	N     int
}

// Period calculates the figures of a period. The time to release runs from the
// production to the first release.
func (s *Service) Period(from, to time.Time) (Report, error) {
	r := Report{Deviations: map[string]int{}}
	in := func(t time.Time) bool { return !t.IsZero() && !t.Before(from) && t.Before(to) }
	err := s.db.View(func(tx *store.Tx) error {
		figures := map[int64]*ProductFigures{}
		var times []time.Duration
		for _, d := range s.decisions.List(tx, func(d Decision) bool { return d.State == DecisionDone && in(d.DoneAt) }) {
			switch d.Kind {
			case DecideConditional:
				r.Conditional++
			case DecideBlock:
				r.Blocked++
			}
		}
		for _, b := range s.batches.List(tx, nil) {
			if in(b.CreatedAt) && b.ParentID == 0 {
				r.Registered++
			}
			released := in(b.ReleasedAt)
			rejected := b.Status == StatusRejected && in(b.Since)
			if !released && !rejected {
				continue
			}
			f := figures[b.ProductID]
			if f == nil {
				p, err := s.products.Get(tx, b.ProductID)
				if err != nil {
					return err
				}
				f = &ProductFigures{Product: p}
				figures[b.ProductID] = f
			}
			if rejected {
				r.Rejected++
				f.Rejected++
				f.RejQty = tidy(f.RejQty + b.Quantity)
				continue
			}
			r.Released++
			f.Released++
			if s.deviations.Count(tx, func(d Deviation) bool { return d.BatchID == b.ID && d.Outcome != OutcomeEntry }) == 0 {
				f.First++
			}
			t := b.ReleasedAt.Sub(b.MadeAt)
			times = append(times, t)
			f.total += t
			f.timed++
			f.Longest = max(f.Longest, t)
		}
		for _, f := range figures {
			if f.timed > 0 {
				f.Average = f.total / time.Duration(f.timed)
			}
			r.Products = append(r.Products, *f)
		}
		if n := len(times); n > 0 {
			sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
			r.Median = (times[(n-1)/2] + times[n/2]) / 2
		}
		causes := map[string]int{}
		for _, d := range s.deviations.List(tx, func(d Deviation) bool { return in(d.CreatedAt) && d.CopyOf == 0 && d.Outcome != OutcomeEntry }) {
			r.Deviations[d.Severity]++
			causes[d.Title]++
		}
		for title, n := range causes {
			r.Causes = append(r.Causes, Cause{title, n})
		}
		return nil
	})
	sort.Slice(r.Products, func(i, j int) bool { return r.Products[i].Product.Code < r.Products[j].Product.Code })
	sort.Slice(r.Causes, func(i, j int) bool {
		if r.Causes[i].N != r.Causes[j].N {
			return r.Causes[i].N > r.Causes[j].N
		}
		return r.Causes[i].Title < r.Causes[j].Title
	})
	if len(r.Causes) > 15 {
		r.Causes = r.Causes[:15]
	}
	return r, err
}
