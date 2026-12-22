package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/files"
	"zenvosoft.com/batch-release-approval-app/internal/platform/audit"
	"zenvosoft.com/batch-release-approval-app/internal/platform/fault"
	"zenvosoft.com/batch-release-approval-app/internal/platform/store"
)

// Service is the entry point to all operations.
type Service struct {
	db         *store.DB
	log        *audit.Log
	files      *files.Store
	settings   *store.Table[Settings, *Settings]
	products   *store.Table[Product, *Product]
	plans      *store.Table[PlanItem, *PlanItem]
	batches    *store.Table[Batch, *Batch]
	checks     *store.Table[Check, *Check]
	deviations *store.Table[Deviation, *Deviation]
	decisions  *store.Table[Decision, *Decision]
	shipments  *store.Table[Shipment, *Shipment]
	documents  *store.Table[Document, *Document]
}

// New registers the tables.
func New(db *store.DB, log *audit.Log, f *files.Store) *Service {
	return &Service{
		db:         db,
		log:        log,
		files:      f,
		settings:   store.NewTable[Settings](db, "settings"),
		products:   store.NewTable[Product](db, "products"),
		plans:      store.NewTable[PlanItem](db, "plans"),
		batches:    store.NewTable[Batch](db, "batches"),
		checks:     store.NewTable[Check](db, "checks"),
		deviations: store.NewTable[Deviation](db, "deviations"),
		decisions:  store.NewTable[Decision](db, "decisions"),
		shipments:  store.NewTable[Shipment](db, "shipments"),
		documents:  store.NewTable[Document](db, "documents"),
	}
}

func (s *Service) rules(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return defaults()
}

// Settings returns the common settings.
func (s *Service) Settings() (Settings, error) {
	var v Settings
	err := s.db.View(func(tx *store.Tx) error {
		v = s.rules(tx)
		return nil
	})
	return v, err
}

// SaveSettings replaces the common settings.
func (s *Service) SaveSettings(actor string, v Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		old, exists := s.settings.First(tx, nil)
		var err error
		if exists {
			v.Meta = old.Meta
			err = s.settings.Update(tx, &v)
		} else {
			err = s.settings.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("Password at a decision: %t", v.Password))
	})
}

// SaveProduct adds a product when p.ID is zero and changes it otherwise.
func (s *Service) SaveProduct(actor string, p Product) (int64, error) {
	if p.ShelfDays > 0 && p.Rules.MinLifeDays >= p.ShelfDays {
		return 0, fault.Invalid("min_life_days", "The product lives %d days, so %d days cannot be left at the release.", p.ShelfDays, p.Rules.MinLifeDays)
	}
	if p.ShelfDays == 0 && p.Rules.MinLifeDays > 0 {
		return 0, fault.Invalid("shelf_days", "Enter the shelf life first.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.products.First(tx, func(x Product) bool { return x.ID != p.ID && same(x.Code, p.Code) }); dup {
			return fault.Invalid("code", "Product %s already exists.", p.Code)
		}
		detail := fmt.Sprintf("%s, %d signatures, hold %d h, shelf life %d days, %d days left, conditional release %t",
			p.Label(), p.Rules.Approvals, p.Rules.HoldHours, p.ShelfDays, p.Rules.MinLifeDays, p.Rules.Conditional)
		if p.ID == 0 {
			p.Active = true
			if err := s.products.Insert(tx, &p); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "product", p.ID, detail)
		}
		old, err := s.products.Get(tx, p.ID)
		if err != nil {
			return err
		}
		if old.Unit != p.Unit && s.batches.Count(tx, func(b Batch) bool { return b.ProductID == p.ID }) > 0 {
			return fault.Invalid("unit", "There are batches in %s, so the unit cannot change.", old.Unit)
		}
		p.Meta = old.Meta
		if err := s.products.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "product", p.ID, detail)
	})
	return p.ID, err
}

// ProductRow is a product with the size of its release plan.
type ProductRow struct {
	Product Product
	Points  int
	OnHold  int
}

// Products lists products by code.
func (s *Service) Products(search string, activeOnly bool) ([]ProductRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []ProductRow
	err := s.db.View(func(tx *store.Tx) error {
		points, hold := map[int64]int{}, map[int64]int{}
		for _, i := range s.plans.List(tx, nil) {
			points[i.ProductID]++
		}
		for _, b := range s.batches.List(tx, func(b Batch) bool { return b.Status == StatusHold }) {
			hold[b.ProductID]++
		}
		for _, p := range s.products.List(tx, func(p Product) bool {
			return (p.Active || !activeOnly) && strings.Contains(strings.ToLower(p.Label()), search)
		}) {
			out = append(out, ProductRow{p, points[p.ID], hold[p.ID]})
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Product.Code < out[j].Product.Code })
	return out, err
}

// ProductView is everything shown on a product page.
type ProductView struct {
	Product Product
	Plan    []PlanItem
	History []audit.Entry
}

// ProductDetail loads a product page.
func (s *Service) ProductDetail(id int64) (ProductView, error) {
	var v ProductView
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Product, err = s.products.Get(tx, id); err != nil {
			return err
		}
		v.Plan = s.plans.List(tx, func(i PlanItem) bool { return i.ProductID == id })
		v.History = s.log.For(tx, "product", id)
		return nil
	})
	return v, err
}

func (r Requirement) validate() (Requirement, error) {
	if r.Kind != KindNumber {
		r.Unit, r.HasMin, r.HasMax, r.Min, r.Max = "", false, false, 0, 0
	} else {
		if !r.HasMin && !r.HasMax {
			return r, fault.Invalid("min", "A value needs a lower or an upper limit.")
		}
		if r.HasMin && r.HasMax && r.Min > r.Max {
			return r, fault.Invalid("max", "The upper limit is below the lower limit.")
		}
	}
	return r, nil
}

// SavePlanItem adds a requirement to the plan of a product, or replaces the
// one with the same title. Batches that are registered keep theirs.
func (s *Service) SavePlanItem(actor string, productID int64, r Requirement) error {
	r, err := r.validate()
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.products.Get(tx, productID)
		if err != nil {
			return err
		}
		if r.Late && !p.Rules.Conditional {
			return fault.Invalid("late", "%s has no conditional release, so nothing can follow later.", p.Code)
		}
		i, exists := s.plans.First(tx, func(x PlanItem) bool { return x.ProductID == productID && same(x.Requirement.Title, r.Title) })
		i.ProductID, i.Requirement = productID, r
		action := "added requirement"
		if exists {
			action = "changed requirement"
			err = s.plans.Update(tx, &i)
		} else {
			err = s.plans.Insert(tx, &i)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "product", productID, strings.TrimSuffix(strings.TrimSpace(fmt.Sprintf("%s (%s) %s", r.Title, r.KindText(), r.Text())), "."))
	})
}

// DeletePlanItem removes a requirement from the plan of a product.
func (s *Service) DeletePlanItem(actor string, id int64) (int64, error) {
	var productID int64
	err := s.db.Update(func(tx *store.Tx) error {
		i, err := s.plans.Get(tx, id)
		if err != nil {
			return err
		}
		productID = i.ProductID
		if err := s.plans.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed requirement", "product", productID, i.Requirement.Title)
	})
	return productID, err
}

// Register puts a new batch on hold with the requirements of its product.
//
//	expiry = day of production + shelf life, unless a day is given
func (s *Service) Register(actor string, b Batch) (int64, error) {
	b.Quantity = tidy(b.Quantity)
	if b.Quantity <= 0 {
		return 0, fault.Invalid("quantity", "The quantity must be above 0.")
	}
	if b.MadeAt.After(time.Now().Add(5 * time.Minute)) {
		return 0, fault.Invalid("made_at", "The batch cannot have been made in the future.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.products.Get(tx, b.ProductID)
		if err != nil || !p.Active {
			return fault.Invalid("product_id", "Choose an active product.")
		}
		if err := s.freeLot(tx, b.ProductID, b.Lot); err != nil {
			return err
		}
		plan := s.plans.List(tx, func(i PlanItem) bool { return i.ProductID == b.ProductID })
		if len(plan) == 0 {
			return fault.Invalid("product_id", "%s has no release requirements yet. Quality must enter them first.", p.Code)
		}
		if b.Expires.IsZero() && p.ShelfDays > 0 {
			y, m, d := b.MadeAt.Local().Date()
			b.Expires = time.Date(y, m, d+int(p.ShelfDays), 0, 0, 0, 0, time.Local).UTC()
		}
		if !b.Expires.IsZero() && b.Expires.Local().Before(b.MadeAt.Local().AddDate(0, 0, -1)) {
			return fault.Invalid("expires", "The batch cannot expire before it was made.")
		}
		b.Original, b.Rules, b.Status, b.Since, b.RegBy = b.Quantity, p.Rules, StatusHold, time.Now().UTC(), actor
		if err := s.batches.Insert(tx, &b); err != nil {
			return err
		}
		for _, i := range plan {
			if err := s.checks.Insert(tx, &Check{BatchID: b.ID, Requirement: i.Requirement, Status: CheckOpen}); err != nil {
				return err
			}
		}
		return s.log.Add(tx, actor, "registered, on hold", "batch", b.ID, fmt.Sprintf("%s lot %s, %s %s", p.Code, b.Lot, Number(b.Quantity), p.Unit))
	})
	return b.ID, err
}

func (s *Service) freeLot(tx *store.Tx, productID int64, lot string) error {
	if _, dup := s.batches.First(tx, func(x Batch) bool { return x.ProductID == productID && same(x.Lot, lot) }); dup {
		return fault.Invalid("lot", "Lot %s of this product already exists.", lot)
	}
	return nil
}

// Move records where a batch is stored.
func (s *Service) Move(actor string, id int64, location string) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		old := b.Location
		b.Location = location
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "moved", "batch", id, old+" to "+location)
	})
}

// shipped adds up what left of a batch.
func (s *Service) shipped(tx *store.Tx, id int64) float64 {
	sum := 0.0
	for _, x := range s.shipments.List(tx, func(x Shipment) bool { return x.BatchID == id }) {
		sum += x.Quantity
	}
	return tidy(sum)
}

// Split takes a part of a batch out and gives it its own status. The part gets
// the evidence and the deviations of the batch. A deviation in moved concerns
// only the part and leaves the batch.
func (s *Service) Split(actor string, id int64, lot string, quantity float64, reason string, moved map[int64]bool) (int64, error) {
	quantity = tidy(quantity)
	var child Batch
	err := s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		if b.Status != StatusHold && b.Status != StatusBlocked {
			return fault.Invalid("", "Only a batch on hold or blocked can be split.")
		}
		left := tidy(b.Quantity - s.shipped(tx, id))
		if quantity <= 0 || quantity > left || quantity >= b.Quantity {
			return fault.Invalid("quantity", "The part must be above 0 and below the quantity of the batch. In stock: %s.", Number(left))
		}
		if err := s.freeLot(tx, b.ProductID, lot); err != nil {
			return err
		}
		child = b
		child.ParentID, child.Lot, child.Quantity, child.Original, child.RegBy = id, lot, quantity, quantity, actor
		if err := s.batches.Insert(tx, &child); err != nil {
			return err
		}
		b.Quantity = tidy(b.Quantity - quantity)
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		checks, deviations := map[int64]int64{}, map[int64]int64{}
		own := s.checks.List(tx, func(c Check) bool { return c.BatchID == id })
		for _, c := range own {
			old := c.ID
			c.BatchID = child.ID
			if err := s.checks.Insert(tx, &c); err != nil {
				return err
			}
			checks[old] = c.ID
		}
		documents := s.documents.List(tx, func(d Document) bool { return d.BatchID == id })
		for _, d := range s.deviations.List(tx, func(d Deviation) bool { return d.BatchID == id }) {
			old := d.ID
			if moved[old] {
				if d.CheckID != 0 {
					return fault.Invalid("", "%s comes from a requirement and concerns the whole batch.", d.Number())
				}
				d.BatchID = child.ID
				if err := s.deviations.Update(tx, &d); err != nil {
					return err
				}
				deviations[old] = old
				if err := s.log.Add(tx, actor, "moved "+d.Number(), "batch", id, "to lot "+lot); err != nil {
					return err
				}
				continue
			}
			d.BatchID, d.CheckID, d.CopyOf = child.ID, checks[d.CheckID], old
			if err := s.deviations.Insert(tx, &d); err != nil {
				return err
			}
			deviations[old] = d.ID
		}
		for _, c := range own {
			if c.DeviationID == 0 {
				continue
			}
			n, err := s.checks.Get(tx, checks[c.ID])
			if err != nil {
				return err
			}
			n.DeviationID = deviations[c.DeviationID]
			if err := s.checks.Update(tx, &n); err != nil {
				return err
			}
		}
		for _, d := range documents {
			gone := moved[d.DeviationID]
			d.BatchID, d.CheckID, d.DeviationID = child.ID, checks[d.CheckID], deviations[d.DeviationID]
			if gone {
				err = s.documents.Update(tx, &d)
			} else {
				err = s.documents.Insert(tx, &d)
			}
			if err != nil {
				return err
			}
		}
		if err := s.dropProposal(tx, actor, id, "the batch was split"); err != nil {
			return err
		}
		if err := s.log.Add(tx, actor, "split", "batch", id, fmt.Sprintf("%s to lot %s: %s", Number(quantity), lot, reason)); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "split off", "batch", child.ID, fmt.Sprintf("%s from lot %s: %s", Number(quantity), b.Lot, reason))
	})
	return child.ID, err
}

// Dispose records what happened to a rejected batch.
func (s *Service) Dispose(actor string, id int64, how, record string) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		if b.Status != StatusRejected {
			return fault.Invalid("", "The batch is not rejected.")
		}
		if b.Disposal != "" {
			return fault.Invalid("", "This is already recorded: %s.", b.Disposal)
		}
		b.Disposal, b.DisposalID, b.DisposedBy, b.DisposedAt = how, record, actor, time.Now().UTC()
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "disposal", "batch", id, how+", "+record)
	})
}
