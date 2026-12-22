package handlers

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"zenvosoft.com/batch-release-approval-app/internal/domain"
	"zenvosoft.com/batch-release-approval-app/internal/platform/web"
)

func statusOptions() []web.Option {
	out := []web.Option{{Value: "ready", Label: "Ready for the decision"}, {Value: "sign", Label: "Waiting for the second signature"}, {Value: "stock", Label: "May leave, in stock"}}
	for _, s := range domain.Statuses {
		out = append(out, web.Option{Value: s, Label: domain.StatusLabel(s)})
	}
	return out
}

func (h *handler) batchList(c *web.Ctx) error {
	q, status := c.Query("q"), c.Query("status")
	list, err := h.svc.Batches(q, status)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 25)
	return c.Render("batches", "Batches", struct {
		Q, Status string
		Statuses  []web.Option
		Rows      []domain.BatchRow
		Pager     web.Pager
		Export    string
	}{q, status, statusOptions(), items, pager, "/batches.csv?" + url.Values{"q": {q}, "status": {status}}.Encode()})
}

func (h *handler) batchCSV(c *web.Ctx) error {
	list, err := h.svc.Batches(c.Query("q"), c.Query("status"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		b := r.Batch
		rows = append(rows, []string{b.Number(), r.Product.Code, r.Product.Name, b.Lot, b.StatusText(), web.FormatDateTime(b.Since), domain.Number(b.Quantity), domain.Number(r.Left), r.Product.Unit,
			web.FormatDateTime(b.MadeAt), web.FormatDate(b.Expires), b.Order, b.Location, strconv.Itoa(r.Done), strconv.Itoa(r.Points), strconv.Itoa(r.Open),
			web.FormatDateTime(b.ReleasedAt), strings.Join(r.Blockers, "; "), b.Condition.Text, web.FormatDate(b.Condition.Due), b.Disposal})
	}
	return c.CSV("batches.csv", []string{"Batch", "Product", "Name", "Lot", "Status", "Since", "Quantity", "In stock", "Unit", "Made at", "Expires", "Order", "Location",
		"Requirements settled", "Requirements", "Open deviations", "First release", "Missing", "Condition", "Condition ends", "Disposal"}, rows)
}

type batchForm struct {
	F        *web.Form
	Products []web.Option
}

func (h *handler) batchForm(f *web.Form) (batchForm, error) {
	d := batchForm{F: f}
	products, err := h.svc.Products("", true)
	for _, p := range products {
		if p.Points > 0 {
			d.Products = append(d.Products, web.Option{Value: web.IDString(p.Product.ID), Label: p.Product.Label() + ", " + p.Product.Unit})
		}
	}
	return d, err
}

func (h *handler) batchNew(c *web.Ctx) error {
	d, err := h.batchForm(web.NewForm(map[string]string{"product_id": c.Query("product")}))
	if err != nil {
		return err
	}
	return c.Render("batch_form", "Register a batch", d)
}

func (h *handler) batchAdd(c *web.Ctx) error {
	f := c.Form()
	b := domain.Batch{
		ProductID: f.ID("product_id", "Product", true),
		Lot:       f.Text("lot", "Lot", 60, true),
		Quantity:  f.Float("quantity", "Quantity", 0, 1e9, true),
		MadeAt:    f.DateTime("made_at", "Made at", true).UTC(),
		Order:     f.Text("order", "Order", 60, false),
		Location:  f.Text("location", "Location", 60, false),
	}
	if t := f.Date("expires", "Expires", false); !t.IsZero() {
		b.Expires = t.UTC()
	}
	if f.OK() {
		id, err := h.svc.Register(c.Actor(), b)
		if err == nil {
			return c.Redirect(batchPath(id), "ok", "Registered. The batch is on hold. Print the hold label.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.batchForm(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("batch_form", "Register a batch", d)
}

func (h *handler) batch(c *web.Ctx) (domain.BatchView, error) {
	id, err := c.PathID()
	if err != nil {
		return domain.BatchView{}, err
	}
	return h.svc.BatchDetail(id, c.Actor())
}

func disposalOptions() []web.Option {
	var out []web.Option
	for _, d := range domain.Disposals {
		out = append(out, web.Option{Value: d, Label: d})
	}
	return out
}

func (h *handler) batchShow(c *web.Ctx) error {
	v, err := h.batch(c)
	if err != nil {
		return err
	}
	return c.Render("batch", v.Batch.Lot+" "+v.Product.Code, struct {
		domain.BatchView
		F         *web.Form
		Disposals []web.Option
		Me        string
	}{v, web.NewForm(map[string]string{"recipient": v.Batch.Condition.Recipient}), disposalOptions(), c.Actor()})
}

type bar struct{ X, W int }

// bars39 encodes text as Code 39: nine elements a character, wide ones three
// times as wide, bars and gaps in turn, one narrow gap between characters.
func bars39(text string) (bars []bar, width int) {
	codes := map[rune]string{'0': "000110100", '1': "100100001", '2': "001100001", '3': "101100000", '4': "000110001", '5': "100110000",
		'6': "001110000", '7': "000100101", '8': "100100100", '9': "001100100", 'B': "001001001", '*': "010010100"}
	x := 10 // quiet zone
	for _, ch := range "*" + text + "*" {
		for i, e := range codes[ch] {
			w := 1
			if e == '1' {
				w = 3
			}
			if i%2 == 0 {
				bars = append(bars, bar{x, w})
			}
			x += w
		}
		x++
	}
	return bars, x + 9
}

func (h *handler) batchLabel(c *web.Ctx) error {
	v, err := h.batch(c)
	if err != nil {
		return err
	}
	bars, width := bars39(v.Batch.Number())
	return c.Render("label", "Label "+v.Batch.Lot, struct {
		domain.BatchView
		Bars  []bar
		Width int
	}{v, bars, width})
}

func (h *handler) certificate(c *web.Ctx) error {
	v, err := h.batch(c)
	if err != nil {
		return err
	}
	if v.Batch.Status != domain.StatusReleased && v.Batch.Status != domain.StatusConditional {
		return c.Redirect(batchPath(v.Batch.ID), "error", "There is no release certificate, because the batch is "+strings.ToLower(v.Batch.StatusText())+".")
	}
	return c.Render("certificate", "Release certificate "+v.Batch.Lot, v)
}

// act runs an action of a small form and returns to the batch.
func (h *handler) act(c *web.Ctx, message string, do func(id int64, f *web.Form) (int64, error)) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	batch, err := do(id, c.Form())
	if err != nil {
		return err
	}
	return c.Redirect(batchPath(batch), "ok", message)
}

// reasoned is act with one required text.
func (h *handler) reasoned(c *web.Ctx, message string, do func(actor string, id int64, reason string) (int64, error)) error {
	return h.act(c, message, func(id int64, f *web.Form) (int64, error) {
		reason := f.Text("reason", "Reason", 500, true)
		if !f.OK() {
			return 0, formFault(f)
		}
		return do(c.Actor(), id, reason)
	})
}

func (h *handler) batchMove(c *web.Ctx) error {
	return h.act(c, "Location saved.", func(id int64, f *web.Form) (int64, error) {
		location := f.Text("location", "Location", 60, true)
		if !f.OK() {
			return 0, formFault(f)
		}
		return id, h.svc.Move(c.Actor(), id, location)
	})
}

func (h *handler) dispose(c *web.Ctx) error {
	return h.act(c, "Recorded.", func(id int64, f *web.Form) (int64, error) {
		how := f.Choice("how", "What happened", disposalOptions(), true)
		record := f.Text("record", "Record", 100, true)
		if !f.OK() {
			return 0, formFault(f)
		}
		return id, h.svc.Dispose(c.Actor(), id, how, record)
	})
}

func (h *handler) ship(c *web.Ctx) error {
	return h.act(c, "Shipment booked.", func(id int64, f *web.Form) (int64, error) {
		x := domain.Shipment{BatchID: id, Quantity: f.Float("quantity", "Quantity", 0, 1e9, true),
			Recipient: f.Text("recipient", "Recipient", 100, true), Reference: f.Text("reference", "Delivery note", 60, false)}
		if !f.OK() {
			return 0, formFault(f)
		}
		_, err := h.svc.Ship(c.Actor(), x)
		return id, err
	})
}

func (h *handler) shipmentReturn(c *web.Ctx) error {
	return h.act(c, "Return recorded. The goods are not added to the stock that may leave.", func(id int64, f *web.Form) (int64, error) {
		quantity := f.Float("quantity", "Quantity", 0, 1e9, true)
		note := f.Text("note", "Note", 300, false)
		if !f.OK() {
			return 0, formFault(f)
		}
		return h.svc.Return(c.Actor(), id, quantity, note)
	})
}

type splitData struct {
	domain.BatchView
	F     *web.Form
	Loose []domain.DeviationRow // can move with the part
}

func (h *handler) splitData(c *web.Ctx, f *web.Form) (splitData, error) {
	v, err := h.batch(c)
	d := splitData{BatchView: v, F: f}
	for _, x := range v.Deviations {
		if x.Deviation.CheckID == 0 {
			d.Loose = append(d.Loose, x)
		}
	}
	return d, err
}

func (h *handler) splitForm(c *web.Ctx) error {
	d, err := h.splitData(c, web.NewForm(nil))
	if err != nil {
		return err
	}
	d.F.Values.Set("lot", fmt.Sprintf("%s-%d", d.Batch.Lot, len(d.Parts)+1))
	return c.Render("split", "Split lot "+d.Batch.Lot, d)
}

func (h *handler) split(c *web.Ctx) error {
	f := c.Form()
	d, err := h.splitData(c, f)
	if err != nil {
		return err
	}
	lot := f.Text("lot", "Lot of the part", 60, true)
	quantity := f.Float("quantity", "Quantity", 0, 1e9, true)
	reason := f.Text("reason", "Reason", 500, true)
	moved := map[int64]bool{}
	for _, x := range d.Loose {
		moved[x.Deviation.ID] = f.Bool(fmt.Sprintf("dev_%d", x.Deviation.ID))
	}
	if f.OK() {
		id, err := h.svc.Split(c.Actor(), d.Batch.ID, lot, quantity, reason, moved)
		if err == nil {
			return c.Redirect(batchPath(id), "ok", "The part is a batch of its own now. Label it.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("split", "Split lot "+d.Batch.Lot, d)
}

var decisionOptions = map[string]string{
	"release": domain.DecideRelease, "conditional": domain.DecideConditional, "reject": domain.DecideReject, "block": domain.DecideBlock, "reopen": domain.DecideReopen,
}

type decideData struct {
	domain.BatchView
	F       *web.Form
	Choices []web.Option
}

func (h *handler) decideData(c *web.Ctx, f *web.Form) (decideData, error) {
	v, err := h.batch(c)
	d := decideData{BatchView: v, F: f}
	add := func(value, label string) { d.Choices = append(d.Choices, web.Option{Value: value, Label: label}) }
	switch v.Batch.Status {
	case domain.StatusHold, domain.StatusBlocked:
		add("release", "Release")
		if v.Batch.Rules.Conditional {
			add("conditional", "Release with a condition")
		}
		add("reject", "Reject")
	case domain.StatusConditional:
		add("release", "Release without the condition")
		add("block", "Block")
	case domain.StatusReleased:
		add("block", "Block")
	case domain.StatusRejected:
		add("reopen", "Take the rejection back, on hold again")
	}
	return d, err
}

func (h *handler) decideForm(c *web.Ctx) error {
	d, err := h.decideData(c, web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("decide", "Decision, lot "+d.Batch.Lot, d)
}

func (h *handler) decide(c *web.Ctx) error {
	f := c.Form()
	d, err := h.decideData(c, f)
	if err != nil {
		return err
	}
	kind := f.Choice("decision", "Decision", d.Choices, true)
	reason := f.Text("reason", "Reason", 1000, false)
	condition := domain.Condition{Text: f.Text("condition", "Condition", 500, false), Recipient: f.Text("recipient", "Recipient", 100, false)}
	if t := f.Date("due", "Valid to", false); !t.IsZero() {
		condition.Due = t.UTC()
	}
	if f.OK() {
		err := h.sign(c, f)
		if err == nil {
			var done bool
			done, err = h.svc.Decide(c.Actor(), d.Batch.ID, decisionOptions[kind], reason, condition)
			if err == nil {
				message := "Signed. The decision is effective."
				if !done {
					message = "First signature given. The batch stays where it is until somebody else signs too."
				}
				return c.Redirect(batchPath(d.Batch.ID), "ok", message)
			}
		}
		if !f.Absorb(err) {
			return err
		}
	}
	f.Values.Del("password")
	return c.RenderInvalid("decide", "Decision, lot "+d.Batch.Lot, d)
}

func (h *handler) confirm(c *web.Ctx) error {
	return h.act(c, "Second signature given. The batch is released.", func(id int64, f *web.Form) (int64, error) {
		if err := h.sign(c, f); err != nil {
			return 0, err
		}
		return h.svc.Confirm(c.Actor(), id)
	})
}

func (h *handler) drop(c *web.Ctx) error {
	return h.reasoned(c, "The first signature is dropped.", h.svc.Drop)
}

func (h *handler) checkClear(c *web.Ctx) error {
	return h.reasoned(c, "Evidence cleared. The requirement is open again.", h.svc.Clear)
}

func (h *handler) checkNA(c *web.Ctx) error {
	return h.reasoned(c, "Marked as not applicable.", h.svc.NotApplicable)
}

var passOptions = []web.Option{{Value: "yes", Label: "Meets the requirement"}, {Value: "no", Label: "Does not meet it"}}

type checkData struct {
	Check  domain.Check
	Row    domain.BatchRow
	F      *web.Form
	Passes []web.Option
}

func (h *handler) checkData(c *web.Ctx, f *web.Form) (checkData, error) {
	d := checkData{F: f, Passes: passOptions}
	id, err := c.PathID()
	if err != nil {
		return d, err
	}
	d.Check, d.Row, err = h.svc.CheckDetail(id)
	return d, err
}

func (h *handler) checkForm(c *web.Ctx) error {
	d, err := h.checkData(c, web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("check", d.Check.Requirement.Title, d)
}

func (h *handler) checkEnter(c *web.Ctx) error {
	f := c.Form()
	d, err := h.checkData(c, f)
	if err != nil {
		return err
	}
	e := domain.Evidence{Reference: f.Text("reference", "Document number", 100, false), Note: f.Text("note", "Note", 500, false)}
	if d.Check.Requirement.Kind == domain.KindNumber {
		e.Value = f.Float("value", "Value", -1e12, 1e12, true)
	} else {
		e.Pass = f.Choice("pass", "Judgement", passOptions, true) == "yes"
	}
	e.FileName, e.File = upload(c)
	if f.OK() {
		batch, deviation, err := h.svc.Enter(c.Actor(), d.Check.ID, e)
		if err == nil {
			if deviation.ID != 0 { // saved, but somebody has to act
				return c.Redirect(batchPath(batch), "warn", "Saved. The requirement is not met, so "+deviation.Number()+" was opened.")
			}
			return c.Redirect(batchPath(batch), "ok", "Evidence saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("check", d.Check.Requirement.Title, d)
}
