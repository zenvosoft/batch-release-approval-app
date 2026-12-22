package handlers

import (
	"fmt"
	"net/url"

	"zenvosoft.com/batch-release-approval-app/internal/domain"
	"zenvosoft.com/batch-release-approval-app/internal/platform/audit"
	"zenvosoft.com/batch-release-approval-app/internal/platform/web"
)

var severityOptions = []web.Option{{Value: "minor", Label: "Minor"}, {Value: "major", Label: "Major"}, {Value: "critical", Label: "Critical"}}
var stateOptions = []web.Option{{Value: "open", Label: "Open"}, {Value: "closed", Label: "Closed"}}

func (h *handler) deviationList(c *web.Ctx) error {
	q, state, severity := c.Query("q"), c.Query("state"), c.Query("severity")
	list, err := h.svc.Deviations(q, state, severity)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 25)
	return c.Render("deviations", "Deviations", struct {
		Q, State, Severity string
		States, Severities []web.Option
		Rows               []domain.DeviationRow
		Pager              web.Pager
		Export             string
	}{q, state, severity, stateOptions, severityOptions, items, pager, "/deviations.csv?" + url.Values{"q": {q}, "state": {state}, "severity": {severity}}.Encode()})
}

func (h *handler) deviationCSV(c *web.Ctx) error {
	list, err := h.svc.Deviations(c.Query("q"), c.Query("state"), c.Query("severity"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		d := r.Deviation
		rows = append(rows, []string{d.Number(), r.Product.Code, r.Batch.Lot, d.Severity, d.Title, d.Detail, d.RaisedBy, web.FormatDateTime(d.CreatedAt),
			d.Outcome, d.Assessment, d.ClosedBy, web.FormatDateTime(d.ClosedAt)})
	}
	return c.CSV("deviations.csv", []string{"Deviation", "Product", "Lot", "Severity", "Title", "Detail", "Raised by", "Raised at", "Outcome", "Assessment", "Closed by", "Closed at"}, rows)
}

type deviationForm struct {
	Batch      domain.BatchView
	F          *web.Form
	Severities []web.Option
}

func (h *handler) deviationForm(c *web.Ctx) error {
	v, err := h.batch(c)
	if err != nil {
		return err
	}
	return c.Render("deviation_form", "Report a deviation", deviationForm{v, web.NewForm(nil), severityOptions})
}

func (h *handler) deviationAdd(c *web.Ctx) error {
	v, err := h.batch(c)
	if err != nil {
		return err
	}
	f := c.Form()
	d := domain.Deviation{BatchID: v.Batch.ID, Severity: f.Choice("severity", "Severity", severityOptions, true),
		Title: f.Text("title", "Title", 100, true), Detail: f.Text("detail", "What happened", 3000, true)}
	name, raw := upload(c)
	if f.OK() {
		id, err := h.svc.Raise(c.Actor(), d, name, raw)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/deviations/%d", id), "ok", "Deviation saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("deviation_form", "Report a deviation", deviationForm{v, f, severityOptions})
}

func (h *handler) deviationShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, history, err := h.svc.DeviationDetail(id)
	if err != nil {
		return err
	}
	return c.Render("deviation", r.Deviation.Number(), struct {
		domain.DeviationRow
		History []audit.Entry
		Me      string
	}{r, history, c.Actor()})
}

func (h *handler) deviationAct(c *web.Ctx, message string, do func(id int64, f *web.Form) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := do(id, c.Form()); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/deviations/%d", id), "ok", message)
}

func (h *handler) deviationClose(c *web.Ctx) error {
	return h.deviationAct(c, "Assessment saved.", func(id int64, f *web.Form) error {
		outcome := f.Choice("outcome", "Outcome", []web.Option{{Value: domain.OutcomeNone}, {Value: domain.OutcomeAccepted}, {Value: domain.OutcomeBad}}, true)
		assessment := f.Text("assessment", "Assessment", 3000, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.Close(c.Actor(), id, outcome, assessment)
	})
}

func (h *handler) deviationReopen(c *web.Ctx) error {
	return h.deviationAct(c, "Reopened.", func(id int64, f *web.Form) error {
		reason := f.Text("reason", "Reason", 500, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.ReopenDeviation(c.Actor(), id, reason)
	})
}

func (h *handler) shipmentList(c *web.Ctx) error {
	q := c.Query("q")
	list, err := h.svc.Shipments(q)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 50)
	return c.Render("shipments", "Shipments", struct {
		Q      string
		Rows   []domain.ShipmentRow
		Pager  web.Pager
		Export string
	}{q, items, pager, "/shipments.csv?" + url.Values{"q": {q}}.Encode()})
}

func (h *handler) shipmentCSV(c *web.Ctx) error {
	list, err := h.svc.Shipments(c.Query("q"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		x := r.Shipment
		rows = append(rows, []string{web.FormatDateTime(x.CreatedAt), r.Product.Code, r.Batch.Lot, domain.Number(x.Quantity), r.Product.Unit, x.Recipient, x.Reference, x.By,
			domain.Number(x.Returned), r.Batch.StatusText()})
	}
	return c.CSV("shipments.csv", []string{"Shipped at", "Product", "Lot", "Quantity", "Unit", "Recipient", "Delivery note", "By", "Came back", "Status of the batch now"}, rows)
}
