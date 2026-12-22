package domain

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/platform/fault"
	"zenvosoft.com/batch-release-approval-app/internal/platform/store"
)

// Evidence is what somebody enters for a requirement.
type Evidence struct {
	Pass      bool // for a check or a document
	Value     float64
	Reference string
	Note      string
	FileName  string
	File      []byte
}

// working loads a batch whose evidence can still change.
func (s *Service) working(tx *store.Tx, id int64) (Batch, error) {
	b, err := s.batches.Get(tx, id)
	if err == nil && !b.Working() {
		err = fault.Invalid("", "Lot %s is %s. Its evidence can no longer change.", b.Lot, strings.ToLower(b.StatusText()))
	}
	return b, err
}

// fileType accepts the usual formats by their content, not by their name.
func fileType(raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(raw, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	}
	return ""
}

// keep writes a file to the disk before the record that names it.
func (s *Service) keep(name string, raw []byte) (Document, error) {
	d := Document{Name: name, Type: fileType(raw), Size: len(raw)}
	if d.Type == "" {
		return d, fault.Invalid("file", "Only PDF, PNG and JPEG files are accepted. The content decides, not the name.")
	}
	var err error
	d.SHA, err = s.files.Put(raw)
	return d, err
}

// Enter saves the evidence for an open requirement. Evidence that does not
// meet the requirement opens a deviation.
func (s *Service) Enter(actor string, checkID int64, e Evidence) (batchID int64, deviation Deviation, err error) {
	var doc Document
	if len(e.File) > 0 {
		if doc, err = s.keep(e.FileName, e.File); err != nil {
			return 0, deviation, err
		}
	}
	err = s.db.Update(func(tx *store.Tx) error {
		c, err := s.checks.Get(tx, checkID)
		if err != nil {
			return err
		}
		batchID = c.BatchID
		b, err := s.working(tx, batchID)
		if err != nil {
			return err
		}
		r := c.Requirement
		if c.Status != CheckOpen {
			return fault.Invalid("", "%s already has evidence. Quality can clear it with a reason.", r.Title)
		}
		pass := e.Pass
		switch r.Kind {
		case KindNumber:
			c.Value = e.Value
			const slack = 1e-9
			pass = !(r.HasMin && e.Value < r.Min-slack) && !(r.HasMax && e.Value > r.Max+slack)
		case KindDocument:
			if e.Reference == "" && doc.SHA == "" {
				return fault.Invalid("reference", "Enter the number of the document or attach it.")
			}
		}
		if r.NeedFile && doc.SHA == "" {
			return fault.Invalid("file", "%s needs a file.", r.Title)
		}
		if !pass && r.Kind != KindNumber && e.Note == "" {
			return fault.Invalid("note", "Describe what does not meet the requirement.")
		}
		c.Reference, c.Note, c.By, c.At, c.Status = e.Reference, e.Note, actor, time.Now().UTC(), CheckPassed
		if doc.SHA != "" {
			doc.BatchID, doc.CheckID, doc.By = batchID, checkID, actor
			if err := s.documents.Insert(tx, &doc); err != nil {
				return err
			}
		}
		if err := s.dropProposal(tx, actor, batchID, "new evidence was entered"); err != nil {
			return err
		}
		if err := s.log.Add(tx, actor, "evidence", "batch", batchID, strings.TrimSuffix(fmt.Sprintf("%s: %s", r.Title, c.ValueText()), ": ")); err != nil {
			return err
		}
		if !pass {
			c.Status = CheckFailed
			detail := e.Note
			if r.Kind == KindNumber {
				detail = strings.TrimSpace(fmt.Sprintf("%s instead of %s. %s", strings.TrimSpace(Number(e.Value)+" "+r.Unit), r.Text(), e.Note))
			}
			deviation = Deviation{BatchID: batchID, CheckID: checkID, Severity: "major", Title: r.Title + " not met", Detail: detail, RaisedBy: actor}
			if err := s.raise(tx, actor, b, &deviation); err != nil {
				return err
			}
			c.DeviationID = deviation.ID
		}
		return s.checks.Update(tx, &c)
	})
	return batchID, deviation, err
}

// Clear removes wrong evidence. Nobody can clear their own evidence that
// failed, so a bad result cannot disappear.
func (s *Service) Clear(actor string, checkID int64, reason string) (int64, error) {
	var batchID int64
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.checks.Get(tx, checkID)
		if err != nil {
			return err
		}
		batchID = c.BatchID
		b, err := s.batches.Get(tx, batchID)
		if err != nil {
			return err
		}
		if b.Status != StatusHold && b.Status != StatusBlocked {
			return fault.Invalid("", "Evidence can be cleared only while the batch is on hold or blocked.")
		}
		if c.Status == CheckOpen {
			return fault.Invalid("", "There is no evidence to clear.")
		}
		if (c.Status == CheckFailed || c.Status == CheckAccepted) && c.By == actor {
			return fault.Denied("You entered this failed evidence, so somebody else must clear it.")
		}
		if c.DeviationID != 0 {
			d, err := s.deviations.Get(tx, c.DeviationID)
			if err != nil {
				return err
			}
			d.Outcome, d.Assessment, d.ClosedBy, d.ClosedAt = OutcomeEntry, reason, actor, time.Now().UTC()
			if err := s.deviations.Update(tx, &d); err != nil {
				return err
			}
		}
		for _, d := range s.documents.List(tx, func(d Document) bool { return d.CheckID == checkID && !d.Cleared }) {
			d.Cleared = true
			if err := s.documents.Update(tx, &d); err != nil {
				return err
			}
		}
		old := c.ValueText()
		c.Status, c.Value, c.Reference, c.Note, c.By, c.At, c.DeviationID = CheckOpen, 0, "", "", "", time.Time{}, 0
		if err := s.checks.Update(tx, &c); err != nil {
			return err
		}
		if err := s.dropProposal(tx, actor, batchID, "evidence was cleared"); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "cleared evidence", "batch", batchID, fmt.Sprintf("%s (%s): %s", c.Requirement.Title, old, reason))
	})
	return batchID, err
}

// NotApplicable marks a requirement that does not concern this batch.
func (s *Service) NotApplicable(actor string, checkID int64, reason string) (int64, error) {
	var batchID int64
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.checks.Get(tx, checkID)
		if err != nil {
			return err
		}
		batchID = c.BatchID
		if _, err := s.working(tx, batchID); err != nil {
			return err
		}
		if c.Status != CheckOpen {
			return fault.Invalid("", "%s already has evidence.", c.Requirement.Title)
		}
		c.Status, c.Note, c.By, c.At = CheckNA, reason, actor, time.Now().UTC()
		if err := s.checks.Update(tx, &c); err != nil {
			return err
		}
		if err := s.dropProposal(tx, actor, batchID, "a requirement was changed"); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "not applicable", "batch", batchID, c.Requirement.Title+": "+reason)
	})
	return batchID, err
}

// raise saves a deviation. A major or critical one blocks a batch that is
// already released.
func (s *Service) raise(tx *store.Tx, actor string, b Batch, d *Deviation) error {
	if err := s.deviations.Insert(tx, d); err != nil {
		return err
	}
	if err := s.log.Add(tx, actor, "raised "+d.Number(), "batch", b.ID, d.Severity+": "+d.Title); err != nil {
		return err
	}
	if err := s.log.Add(tx, actor, "raised", "deviation", d.ID, d.Severity+": "+d.Title); err != nil {
		return err
	}
	if err := s.dropProposal(tx, actor, b.ID, d.Number()+" was raised"); err != nil {
		return err
	}
	if d.Severity == Severities[0] || b.Status != StatusReleased && b.Status != StatusConditional {
		return nil
	}
	x := Decision{BatchID: b.ID, Kind: DecideBlock, Reason: "Automatic because of " + d.Number(), By: actor}
	return s.apply(tx, actor, b, &x)
}

// Raise records a deviation of a batch. A file can go with it.
func (s *Service) Raise(actor string, d Deviation, name string, raw []byte) (int64, error) {
	var doc Document
	if len(raw) > 0 {
		var err error
		if doc, err = s.keep(name, raw); err != nil {
			return 0, err
		}
	}
	err := s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, d.BatchID)
		if err != nil {
			return err
		}
		if b.Status == StatusRejected {
			return fault.Invalid("", "Lot %s is already rejected.", b.Lot)
		}
		d.RaisedBy = actor
		if err := s.raise(tx, actor, b, &d); err != nil {
			return err
		}
		if doc.SHA == "" {
			return nil
		}
		doc.BatchID, doc.DeviationID, doc.By = b.ID, d.ID, actor
		return s.documents.Insert(tx, &doc)
	})
	return d.ID, err
}

// Close records the assessment of quality. The person who raised a deviation
// cannot close it.
func (s *Service) Close(actor string, id int64, outcome, assessment string) error {
	return s.db.Update(func(tx *store.Tx) error {
		d, err := s.deviations.Get(tx, id)
		if err != nil {
			return err
		}
		if !d.Open() {
			return fault.Invalid("", "%s is already closed.", d.Number())
		}
		if d.RaisedBy == actor {
			return fault.Denied("You raised %s, so somebody else must assess it.", d.Number())
		}
		switch {
		case outcome == OutcomeAccepted && d.Severity == Severities[2]:
			return fault.Invalid("outcome", "A critical deviation cannot be accepted. Reject the batch, or split off the part that is concerned.")
		case outcome == OutcomeNone && d.CheckID != 0:
			return fault.Invalid("outcome", "A requirement was not met. Accept it with a reason or do not accept it. If the entry was wrong, clear the evidence.")
		}
		d.Outcome, d.Assessment, d.ClosedBy, d.ClosedAt = outcome, assessment, actor, time.Now().UTC()
		if err := s.deviations.Update(tx, &d); err != nil {
			return err
		}
		if err := s.linkCheck(tx, d); err != nil {
			return err
		}
		if err := s.dropProposal(tx, actor, d.BatchID, d.Number()+" was assessed"); err != nil {
			return err
		}
		if err := s.log.Add(tx, actor, "closed "+d.Number(), "batch", d.BatchID, outcome+": "+assessment); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "closed", "deviation", id, outcome+": "+assessment)
	})
}

// linkCheck keeps the requirement in step with its deviation.
func (s *Service) linkCheck(tx *store.Tx, d Deviation) error {
	if d.CheckID == 0 {
		return nil
	}
	c, err := s.checks.Get(tx, d.CheckID)
	if err != nil || c.DeviationID != d.ID {
		return err
	}
	c.Status = CheckFailed
	if d.Outcome == OutcomeAccepted {
		c.Status = CheckAccepted
	}
	return s.checks.Update(tx, &c)
}

// ReopenDeviation takes an assessment back while the batch is on hold.
func (s *Service) ReopenDeviation(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		d, err := s.deviations.Get(tx, id)
		if err != nil {
			return err
		}
		b, err := s.batches.Get(tx, d.BatchID)
		if err != nil {
			return err
		}
		if d.Open() || d.Outcome == OutcomeEntry {
			return fault.Invalid("", "%s cannot be reopened.", d.Number())
		}
		if b.Status != StatusHold && b.Status != StatusBlocked {
			return fault.Invalid("", "Block the batch first. It is %s.", strings.ToLower(b.StatusText()))
		}
		old := d.Outcome + ": " + d.Assessment
		d.Outcome, d.Assessment, d.ClosedBy, d.ClosedAt = "", "", "", time.Time{}
		if err := s.deviations.Update(tx, &d); err != nil {
			return err
		}
		if err := s.linkCheck(tx, d); err != nil {
			return err
		}
		if err := s.dropProposal(tx, actor, d.BatchID, d.Number()+" was reopened"); err != nil {
			return err
		}
		if err := s.log.Add(tx, actor, "reopened "+d.Number(), "batch", d.BatchID, reason); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "reopened", "deviation", id, reason+" (was "+old+")")
	})
}

// Document returns a file and its content.
func (s *Service) Document(id int64) (Document, []byte, error) {
	var d Document
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		d, err = s.documents.Get(tx, id)
		return err
	})
	if err != nil {
		return d, nil, err
	}
	raw, err := s.files.Read(d.SHA)
	if err != nil {
		return d, nil, fault.Invalid("", "%s cannot be read: the file is missing or damaged. Restore the evidence folder from your backup.", d.Name)
	}
	return d, raw, nil
}

// DocRow is a file in the list.
type DocRow struct {
	Document Document
	Batch    Batch
	Product  Product
	Problem  string
}

// Documents lists files, newest first. With check, every file is read and
// compared with its fingerprint.
func (s *Service) Documents(search string, check bool) ([]DocRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []DocRow
	err := s.db.View(func(tx *store.Tx) error {
		list := s.documents.List(tx, nil)
		for i := len(list) - 1; i >= 0; i-- {
			r := DocRow{Document: list[i]}
			var err error
			if r.Batch, err = s.batches.Get(tx, r.Document.BatchID); err != nil {
				return err
			}
			if r.Product, err = s.products.Get(tx, r.Batch.ProductID); err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(r.Document.Name+" "+r.Batch.Lot+" "+r.Product.Label()), search) {
				out = append(out, r)
			}
		}
		return nil
	})
	if check && err == nil {
		seen := map[string]string{}
		for i := range out {
			sha := out[i].Document.SHA
			problem, known := seen[sha]
			if !known {
				if _, err := s.files.Read(sha); err != nil {
					problem = "missing or damaged"
				}
				seen[sha] = problem
			}
			out[i].Problem = problem
		}
	}
	return out, err
}
