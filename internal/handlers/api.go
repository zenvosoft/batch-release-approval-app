package handlers

import (
	"net/http"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/domain"
	"zenvosoft.com/batch-release-approval-app/internal/platform/auth"
	"zenvosoft.com/batch-release-approval-app/internal/platform/fault"
	"zenvosoft.com/batch-release-approval-app/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("GET /api/v1/batches", auth.Viewer, h.apiList)
	app.API("POST /api/v1/batches", auth.Operator, h.apiRegister)
	app.API("GET /api/v1/batches/{product}/{lot}", auth.Viewer, h.apiBatch)
	app.API("POST /api/v1/batches/{product}/{lot}/evidence", auth.Operator, h.apiEvidence)
	app.API("POST /api/v1/batches/{product}/{lot}/deviations", auth.Operator, h.apiDeviation)
	app.API("POST /api/v1/batches/{product}/{lot}/shipments", auth.Operator, h.apiShip)
}

type apiCheck struct {
	Requirement string `json:"requirement"`
	Expected    string `json:"expected"`
	Status      string `json:"status"`
	Evidence    string `json:"evidence"`
	By          string `json:"by"`
}

type apiBatch struct {
	Number    string     `json:"number"`
	Product   string     `json:"product"`
	Lot       string     `json:"lot"`
	Status    string     `json:"status"`
	MayShip   bool       `json:"may_ship"`
	Reason    string     `json:"reason"` // why it may not leave
	Quantity  float64    `json:"quantity"`
	InStock   float64    `json:"in_stock"`
	Unit      string     `json:"unit"`
	Expires   string     `json:"expires"`
	Condition string     `json:"condition,omitempty"`
	Recipient string     `json:"only_recipient,omitempty"`
	Missing   []string   `json:"missing"`
	Checks    []apiCheck `json:"requirements,omitempty"`
}

func rowJSON(r domain.BatchRow) apiBatch {
	b := r.Batch
	out := apiBatch{Number: b.Number(), Product: r.Product.Code, Lot: b.Lot, Status: b.Status, Quantity: b.Quantity, InStock: r.Left, Unit: r.Product.Unit,
		Expires: web.FormatDate(b.Expires), Condition: b.Condition.Text, Recipient: b.Condition.Recipient, Missing: r.Blockers}
	if out.Missing == nil {
		out.Missing = []string{}
	}
	return out
}

func (h *handler) apiShow(c *web.Ctx, status int, id int64) error {
	v, err := h.svc.BatchDetail(id, c.Actor())
	if err != nil {
		return err
	}
	out := rowJSON(v.BatchRow)
	out.MayShip, out.Reason = v.NoShip == "", v.NoShip
	for _, x := range v.Checks {
		out.Checks = append(out.Checks, apiCheck{x.Check.Requirement.Title, x.Check.Requirement.Text(), x.Check.Status, x.Check.ValueText(), x.Check.By})
	}
	return c.JSON(status, out)
}

// apiList gives the batches that may leave when no status is named.
func (h *handler) apiList(c *web.Ctx) error {
	status := c.Query("status")
	if status == "" {
		status = "stock"
	}
	known := status == "stock" || status == "ready" || status == "sign"
	for _, s := range domain.Statuses {
		known = known || s == status
	}
	if !known {
		return fault.Invalid("status", "Status %q does not exist.", status)
	}
	list, err := h.svc.Batches("", status)
	if err != nil {
		return err
	}
	type row struct {
		Number    string  `json:"number"`
		Product   string  `json:"product"`
		Lot       string  `json:"lot"`
		Status    string  `json:"status"`
		InStock   float64 `json:"in_stock"`
		Unit      string  `json:"unit"`
		Expires   string  `json:"expires"`
		Recipient string  `json:"only_recipient,omitempty"`
	}
	out := []row{}
	for _, r := range list {
		out = append(out, row{r.Batch.Number(), r.Product.Code, r.Batch.Lot, r.Batch.Status, r.Left, r.Product.Unit, web.FormatDate(r.Batch.Expires), r.Batch.Condition.Recipient})
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiRegister(c *web.Ctx) error {
	var in struct {
		Product  string    `json:"product"`
		Lot      string    `json:"lot"`
		Quantity float64   `json:"quantity"`
		MadeAt   time.Time `json:"made_at"`
		Expires  string    `json:"expires"`
		Order    string    `json:"order"`
		Location string    `json:"location"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"lot": in.Lot, "order": in.Order, "location": in.Location, "expires": in.Expires})
	b := domain.Batch{Lot: f.Text("lot", "lot", 60, true), Order: f.Text("order", "order", 60, false), Location: f.Text("location", "location", 60, false),
		Quantity: in.Quantity, MadeAt: in.MadeAt.UTC()}
	if t := f.Date("expires", "expires", false); !t.IsZero() {
		b.Expires = t.UTC()
	}
	if in.MadeAt.IsZero() {
		f.Fail("made_at", "made_at is required.")
	}
	if in.Quantity > 1e9 {
		f.Fail("quantity", "quantity is too large.")
	}
	if !f.OK() {
		return formFault(f)
	}
	products, err := h.svc.Products("", true)
	if err != nil {
		return err
	}
	for _, p := range products {
		if strings.EqualFold(p.Product.Code, in.Product) {
			b.ProductID = p.Product.ID
		}
	}
	if b.ProductID == 0 {
		return fault.Invalid("product", "Product %q does not exist or is not active.", in.Product)
	}
	id, err := h.svc.Register(c.Actor(), b)
	if err != nil {
		return err
	}
	return h.apiShow(c, http.StatusCreated, id)
}

func (h *handler) find(c *web.Ctx) (domain.Batch, error) {
	return h.svc.FindBatch(c.R.PathValue("product"), c.R.PathValue("lot"))
}

func (h *handler) apiBatch(c *web.Ctx) error {
	b, err := h.find(c)
	if err != nil {
		return err
	}
	return h.apiShow(c, http.StatusOK, b.ID)
}

func (h *handler) apiEvidence(c *web.Ctx) error {
	var in struct {
		Requirement string   `json:"requirement"`
		Value       *float64 `json:"value"`
		Pass        *bool    `json:"pass"`
		Reference   string   `json:"reference"`
		Note        string   `json:"note"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	b, err := h.find(c)
	if err != nil {
		return err
	}
	x, err := h.svc.CheckByTitle(b.ID, in.Requirement)
	if err != nil {
		return fault.Invalid("requirement", "Lot %s has no requirement %q.", b.Lot, in.Requirement)
	}
	f := web.NewForm(map[string]string{"reference": in.Reference, "note": in.Note})
	e := domain.Evidence{Reference: f.Text("reference", "reference", 100, false), Note: f.Text("note", "note", 500, false)}
	if x.Requirement.Kind == domain.KindNumber {
		if in.Value == nil || *in.Value > 1e12 || *in.Value < -1e12 {
			f.Fail("value", "Send the value.")
		} else {
			e.Value = *in.Value
		}
	} else if in.Pass == nil {
		f.Fail("pass", "Send pass as true or false.")
	} else {
		e.Pass = *in.Pass
	}
	if !f.OK() {
		return formFault(f)
	}
	_, deviation, err := h.svc.Enter(c.Actor(), x.ID, e)
	if err != nil {
		return err
	}
	out := map[string]any{"requirement": x.Requirement.Title, "met": deviation.ID == 0}
	if deviation.ID != 0 {
		out["deviation"] = deviation.Number()
	}
	return c.JSON(http.StatusCreated, out)
}

func (h *handler) apiDeviation(c *web.Ctx) error {
	var in struct {
		Severity string `json:"severity"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	b, err := h.find(c)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"severity": in.Severity, "title": in.Title, "detail": in.Detail})
	d := domain.Deviation{BatchID: b.ID, Severity: f.Choice("severity", "severity", severityOptions, true), Title: f.Text("title", "title", 100, true), Detail: f.Text("detail", "detail", 3000, true)}
	if !f.OK() {
		return formFault(f)
	}
	if _, err := h.svc.Raise(c.Actor(), d, "", nil); err != nil {
		return err
	}
	return h.apiShow(c, http.StatusCreated, b.ID)
}

func (h *handler) apiShip(c *web.Ctx) error {
	var in struct {
		Quantity  float64 `json:"quantity"`
		Recipient string  `json:"recipient"`
		Reference string  `json:"reference"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	b, err := h.find(c)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"recipient": in.Recipient, "reference": in.Reference})
	x := domain.Shipment{BatchID: b.ID, Quantity: in.Quantity, Recipient: f.Text("recipient", "recipient", 100, true), Reference: f.Text("reference", "reference", 60, false)}
	if !f.OK() {
		return formFault(f)
	}
	if _, err := h.svc.Ship(c.Actor(), x); err != nil {
		return err
	}
	return h.apiShow(c, http.StatusCreated, b.ID)
}
