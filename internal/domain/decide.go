package domain

import (
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/platform/fault"
	"zenvosoft.com/batch-release-approval-app/internal/platform/store"
)

// points lists what still stops a release. A conditional release may leave
// late requirements and minor deviations open.
func (s *Service) points(tx *store.Tx, b Batch, conditional bool) []string {
	var out []string
	for _, c := range s.checks.List(tx, func(c Check) bool { return c.BatchID == b.ID && !c.Settled() }) {
		switch {
		case c.Status == CheckFailed:
			out = append(out, c.Requirement.Title+" is not met")
		case !conditional || !c.Requirement.Late:
			out = append(out, c.Requirement.Title+" is missing")
		}
	}
	for _, d := range s.deviations.List(tx, func(d Deviation) bool { return d.BatchID == b.ID && d.CheckID == 0 }) {
		switch {
		case d.Outcome == OutcomeBad:
			out = append(out, d.Number()+" is not acceptable")
		case d.Open() && !(conditional && d.Severity == Severities[0]):
			out = append(out, d.Number()+" is open")
		}
	}
	if until := b.HoldUntil(); time.Now().Before(until) {
		out = append(out, "the shortest hold ends "+until.Local().Format("2 Jan 2006 15:04"))
	}
	switch {
	case b.Expired():
		out = append(out, "the shelf life has ended")
	case !b.Expires.IsZero() && b.Rules.MinLifeDays > 0 && b.Expires.Local().Before(today().AddDate(0, 0, int(b.Rules.MinLifeDays))):
		out = append(out, fmt.Sprintf("less than %d days of shelf life are left", b.Rules.MinLifeDays))
	}
	return out
}

func today() time.Time {
	y, m, d := time.Now().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// partial explains why a person may not decide, or returns "". Whoever
// supplied evidence for a batch does not judge it.
func (s *Service) partial(tx *store.Tx, b Batch, actor string) string {
	if c, ok := s.checks.First(tx, func(c Check) bool { return c.BatchID == b.ID && c.By == actor }); ok {
		return fmt.Sprintf("You entered evidence for this batch (%s), so somebody else in quality must decide.", c.Requirement.Title)
	}
	return ""
}

func (s *Service) proposal(tx *store.Tx, batchID int64) (Decision, bool) {
	return s.decisions.First(tx, func(d Decision) bool { return d.BatchID == batchID && d.State == DecisionProposed })
}

// dropProposal cancels a first signature, because the facts have changed.
func (s *Service) dropProposal(tx *store.Tx, actor string, batchID int64, why string) error {
	d, ok := s.proposal(tx, batchID)
	if !ok {
		return nil
	}
	d.State, d.Dropped = DecisionDropped, why
	if err := s.decisions.Update(tx, &d); err != nil {
		return err
	}
	return s.log.Add(tx, actor, "first signature dropped", "batch", batchID, why)
}

// allowed checks a decision against the status, the evidence and the person.
func (s *Service) allowed(tx *store.Tx, actor string, b Batch, d Decision) error {
	from := map[string][]string{
		DecideRelease:     {StatusHold, StatusConditional, StatusBlocked},
		DecideConditional: {StatusHold, StatusBlocked},
		DecideReject:      {StatusHold, StatusBlocked},
		DecideBlock:       {StatusReleased, StatusConditional},
		DecideReopen:      {StatusRejected},
	}[d.Kind]
	ok := false
	for _, x := range from {
		ok = ok || x == b.Status
	}
	if !ok {
		return fault.Invalid("", "Lot %s is %s. This decision is not possible.", b.Lot, strings.ToLower(b.StatusText()))
	}
	if d.Kind == DecideBlock { // everybody in quality can stop a batch at once
		return nil
	}
	if why := s.partial(tx, b, actor); why != "" {
		return fault.Denied("%s", why)
	}
	switch d.Kind {
	case DecideReopen:
		if b.Disposal != "" {
			return fault.Invalid("", "The batch does not exist any more: %s.", b.Disposal)
		}
	case DecideConditional:
		if !b.Rules.Conditional {
			return fault.Invalid("", "This product has no conditional release.")
		}
		if d.Condition.Text == "" {
			return fault.Invalid("condition", "Describe the condition.")
		}
		if d.Condition.Due.IsZero() || over(d.Condition.Due) {
			return fault.Invalid("due", "Choose a day from today on.")
		}
		if !b.Expires.IsZero() && d.Condition.Due.After(b.Expires) {
			return fault.Invalid("due", "The batch expires before that day.")
		}
		if s.points(tx, b, false) == nil {
			return fault.Invalid("", "Nothing is missing. Release the batch without a condition.")
		}
	}
	if d.Kind == DecideRelease || d.Kind == DecideConditional {
		if points := s.points(tx, b, d.Kind == DecideConditional); len(points) > 0 {
			return fault.Invalid("", "The batch cannot be released: %s.", strings.Join(points, "; "))
		}
	}
	return nil
}

// apply changes the status of a batch and closes the decision.
func (s *Service) apply(tx *store.Tx, actor string, b Batch, d *Decision) error {
	now := time.Now().UTC()
	b.Since, b.Condition = now, Condition{}
	switch d.Kind {
	case DecideRelease:
		b.Status = StatusReleased
	case DecideConditional:
		b.Status, b.Condition = StatusConditional, d.Condition
	case DecideReject:
		b.Status = StatusRejected
	case DecideBlock:
		b.Status = StatusBlocked
	case DecideReopen:
		b.Status = StatusHold
	}
	if b.ReleasedAt.IsZero() && (b.Status == StatusReleased || b.Status == StatusConditional) {
		b.ReleasedAt = now
	}
	d.State, d.DoneAt = DecisionDone, now
	var err error
	if d.ID == 0 {
		err = s.decisions.Insert(tx, d)
	} else {
		err = s.decisions.Update(tx, d)
	}
	if err != nil {
		return err
	}
	if err := s.batches.Update(tx, &b); err != nil {
		return err
	}
	return s.log.Add(tx, actor, d.Kind, "batch", b.ID, strings.TrimSpace(d.Reason+" "+d.Condition.Text))
}

// Decide signs a decision. A release that needs two signatures is only
// proposed by the first one. The result reports whether it is effective.
func (s *Service) Decide(actor string, batchID int64, kind, reason string, condition Condition) (bool, error) {
	done := false
	err := s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, batchID)
		if err != nil {
			return err
		}
		d := Decision{BatchID: batchID, Kind: kind, Reason: reason, Condition: condition, By: actor}
		if kind != DecideConditional {
			d.Condition = Condition{}
		}
		if err := s.allowed(tx, actor, b, d); err != nil {
			return err
		}
		if reason == "" && (kind != DecideRelease || b.Status == StatusBlocked) {
			return fault.Invalid("reason", "Enter the reason.")
		}
		if first, waiting := s.proposal(tx, batchID); waiting {
			if kind == DecideRelease || kind == DecideConditional {
				return fault.Invalid("", "A %s signed by %s waits for the second signature. Sign it or drop it.", first.Kind, first.By)
			}
			if err := s.dropProposal(tx, actor, batchID, "another decision was made"); err != nil {
				return err
			}
		}
		if b.Rules.Approvals > 1 && (kind == DecideRelease || kind == DecideConditional) {
			d.State = DecisionProposed
			if err := s.decisions.Insert(tx, &d); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "first signature, "+kind, "batch", batchID, reason)
		}
		done = true
		return s.apply(tx, actor, b, &d)
	})
	return done, err
}

// Confirm gives the second signature. Everything is checked again.
func (s *Service) Confirm(actor string, decisionID int64) (int64, error) {
	var batchID int64
	err := s.db.Update(func(tx *store.Tx) error {
		d, err := s.decisions.Get(tx, decisionID)
		if err != nil {
			return err
		}
		batchID = d.BatchID
		if d.State != DecisionProposed {
			return fault.Invalid("", "This decision does not wait for a signature.")
		}
		if d.By == actor {
			return fault.Denied("You gave the first signature, so somebody else must give the second one.")
		}
		b, err := s.batches.Get(tx, batchID)
		if err != nil {
			return err
		}
		if err := s.allowed(tx, actor, b, d); err != nil {
			return err
		}
		d.Second = actor
		return s.apply(tx, actor, b, &d)
	})
	return batchID, err
}

// Drop takes a first signature back.
func (s *Service) Drop(actor string, decisionID int64, reason string) (int64, error) {
	var batchID int64
	err := s.db.Update(func(tx *store.Tx) error {
		d, err := s.decisions.Get(tx, decisionID)
		if err != nil {
			return err
		}
		batchID = d.BatchID
		if d.State != DecisionProposed {
			return fault.Invalid("", "This decision does not wait for a signature.")
		}
		return s.dropProposal(tx, actor, batchID, reason)
	})
	return batchID, err
}

// noShip explains why a batch may not leave, or returns "".
func (s *Service) noShip(b Batch, recipient string) string {
	switch {
	case b.Status != StatusReleased && b.Status != StatusConditional:
		return fmt.Sprintf("Lot %s is %s.", b.Lot, strings.ToLower(b.StatusText()))
	case b.Expired():
		return fmt.Sprintf("Lot %s has expired.", b.Lot)
	case b.ConditionOver():
		return fmt.Sprintf("The conditional release of lot %s has ended.", b.Lot)
	case b.Status == StatusConditional && b.Condition.Recipient != "" && recipient != "" && !same(recipient, b.Condition.Recipient):
		return fmt.Sprintf("Lot %s may go only to %s.", b.Lot, b.Condition.Recipient)
	}
	return ""
}

// Ship books a quantity that leaves. It is refused unless the batch is
// released, so a warehouse system can ask here before it loads.
func (s *Service) Ship(actor string, x Shipment) (int64, error) {
	x.Quantity = tidy(x.Quantity)
	err := s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, x.BatchID)
		if err != nil {
			return err
		}
		if x.Quantity <= 0 {
			return fault.Invalid("quantity", "The quantity must be above 0.")
		}
		if why := s.noShip(b, x.Recipient); why != "" {
			return fault.Invalid("", "%s It must not leave.", why)
		}
		if left := tidy(b.Quantity - s.shipped(tx, b.ID)); x.Quantity > left {
			return fault.Invalid("quantity", "Only %s of lot %s are left.", Number(left), b.Lot)
		}
		if _, dup := s.shipments.First(tx, func(o Shipment) bool {
			return x.Reference != "" && o.BatchID == x.BatchID && same(o.Reference, x.Reference)
		}); dup {
			return fault.Invalid("reference", "Lot %s is already booked on %s.", b.Lot, x.Reference)
		}
		x.By = actor
		if err := s.shipments.Insert(tx, &x); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "shipped", "batch", b.ID, fmt.Sprintf("%s to %s, %s", Number(x.Quantity), x.Recipient, x.Reference))
	})
	return x.ID, err
}

// Return books goods that came back. They are not added to the stock that may
// leave, because nobody knows how they were stored.
func (s *Service) Return(actor string, id int64, quantity float64, note string) (int64, error) {
	quantity = tidy(quantity)
	var batchID int64
	err := s.db.Update(func(tx *store.Tx) error {
		x, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		batchID = x.BatchID
		if quantity <= 0 || tidy(x.Returned+quantity) > x.Quantity {
			return fault.Invalid("quantity", "%s were shipped and %s are already back.", Number(x.Quantity), Number(x.Returned))
		}
		x.Returned = tidy(x.Returned + quantity)
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "came back", "batch", batchID, fmt.Sprintf("%s from %s. %s", Number(quantity), x.Recipient, note))
	})
	return batchID, err
}
