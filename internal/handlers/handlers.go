// Package handlers connects HTTP routes to the release service.
package handlers

import (
	"errors"
	"fmt"
	"mime"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/batch-release-approval-app/internal/domain"
	"zenvosoft.com/batch-release-approval-app/internal/platform/auth"
	"zenvosoft.com/batch-release-approval-app/internal/platform/fault"
	"zenvosoft.com/batch-release-approval-app/internal/platform/web"
)

type handler struct {
	svc  *domain.Service
	auth *auth.Service
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc, auth: app.Auth}

	app.Page("GET /dashboard", auth.Viewer, h.board)

	app.Page("GET /batches", auth.Viewer, h.batchList)
	app.Page("GET /batches.csv", auth.Viewer, h.batchCSV)
	app.Page("GET /batches/new", auth.Operator, h.batchNew)
	app.Page("POST /batches/new", auth.Operator, h.batchAdd)
	app.Page("GET /batches/{id}", auth.Viewer, h.batchShow)
	app.Page("GET /batches/{id}/label", auth.Viewer, h.batchLabel)
	app.Page("GET /batches/{id}/certificate", auth.Viewer, h.certificate)
	app.Page("POST /batches/{id}/move", auth.Operator, h.batchMove)
	app.Page("GET /batches/{id}/split", auth.Supervisor, h.splitForm)
	app.Page("POST /batches/{id}/split", auth.Supervisor, h.split)
	app.Page("GET /batches/{id}/decide", auth.Supervisor, h.decideForm)
	app.Page("POST /batches/{id}/decide", auth.Supervisor, h.decide)
	app.Page("POST /batches/{id}/dispose", auth.Supervisor, h.dispose)
	app.Page("POST /batches/{id}/ship", auth.Operator, h.ship)
	app.Page("GET /batches/{id}/deviation", auth.Operator, h.deviationForm)
	app.Page("POST /batches/{id}/deviation", auth.Operator, h.deviationAdd)

	app.Page("GET /checks/{id}", auth.Operator, h.checkForm)
	app.Page("POST /checks/{id}", auth.Operator, h.checkEnter)
	app.Page("POST /checks/{id}/clear", auth.Supervisor, h.checkClear)
	app.Page("POST /checks/{id}/na", auth.Supervisor, h.checkNA)
	app.Page("POST /decisions/{id}/confirm", auth.Supervisor, h.confirm)
	app.Page("POST /decisions/{id}/drop", auth.Supervisor, h.drop)

	app.Page("GET /deviations", auth.Viewer, h.deviationList)
	app.Page("GET /deviations.csv", auth.Viewer, h.deviationCSV)
	app.Page("GET /deviations/{id}", auth.Viewer, h.deviationShow)
	app.Page("POST /deviations/{id}/close", auth.Supervisor, h.deviationClose)
	app.Page("POST /deviations/{id}/reopen", auth.Supervisor, h.deviationReopen)

	app.Page("GET /shipments", auth.Viewer, h.shipmentList)
	app.Page("GET /shipments.csv", auth.Viewer, h.shipmentCSV)
	app.Page("POST /shipments/{id}/return", auth.Operator, h.shipmentReturn)

	app.Page("GET /files", auth.Viewer, h.fileList)
	app.Page("GET /files/{id}", auth.Viewer, h.file)

	app.Page("GET /products", auth.Viewer, h.productList)
	app.Page("GET /products/new", auth.Supervisor, h.productNew)
	app.Page("POST /products/new", auth.Supervisor, h.productSave)
	app.Page("GET /products/{id}", auth.Viewer, h.productShow)
	app.Page("GET /products/{id}/edit", auth.Supervisor, h.productEdit)
	app.Page("POST /products/{id}/edit", auth.Supervisor, h.productSave)
	app.Page("POST /products/{id}/plan", auth.Supervisor, h.planSave)
	app.Page("POST /plan/{id}/delete", auth.Supervisor, h.planDelete)

	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /settings", auth.Supervisor, h.settingsForm)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func batchPath(id int64) string { return fmt.Sprintf("/batches/%d", id) }

// pathID reads the ID of an edit page and gives 0 on a page for a new record.
func pathID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// sign checks the password again, so that nobody decides at a screen that a
// colleague left open. Wrong attempts are limited like those of the sign-in.
func (h *handler) sign(c *web.Ctx, f *web.Form) error {
	v, err := h.svc.Settings()
	if err != nil || !v.Password {
		return err
	}
	token, err := h.auth.Login(c.Actor(), f.Values.Get("password"), "signature")
	switch {
	case errors.Is(err, auth.ErrBadLogin):
		return fault.Invalid("password", "The password is wrong. Nothing was signed.")
	case errors.Is(err, auth.ErrLocked):
		return fault.Invalid("password", "Too many wrong passwords. Try again in a few minutes.")
	case err != nil:
		return err
	}
	h.auth.Logout(token) // only the check was wanted, not a session
	return nil
}

// upload returns an optional file with its name.
func upload(c *web.Ctx) (string, []byte) {
	raw, err := c.Upload("file")
	if err != nil || len(raw) == 0 {
		return "", nil
	}
	name := path.Base(strings.ReplaceAll(c.R.MultipartForm.File["file"][0].Filename, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 100 {
		name = string(r[len(r)-100:])
	}
	if strings.Trim(name, ". ") == "" {
		name = "file"
	}
	return name, raw
}

func (h *handler) board(c *web.Ctx) error {
	b, err := h.svc.Board()
	if err != nil {
		return err
	}
	return c.Render("board", "Overview", b)
}

func (h *handler) reports(c *web.Ctx) error {
	now := time.Now()
	f := web.NewForm(map[string]string{"from": c.Query("from"), "to": c.Query("to")})
	if f.Get("from") == "" {
		f.Values.Set("from", web.FormatDate(now.AddDate(0, 0, -29)))
	}
	if f.Get("to") == "" {
		f.Values.Set("to", web.FormatDate(now))
	}
	from, to := f.Date("from", "From", true), f.Date("to", "To", true)
	if f.OK() && to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
	}
	type data struct {
		F      *web.Form
		R      domain.Report
		Causes []web.Point
	}
	d := data{F: f}
	if !f.OK() {
		return c.RenderInvalid("reports", "Reports", d)
	}
	var err error
	if d.R, err = h.svc.Period(from, to.AddDate(0, 0, 1)); err != nil {
		return err
	}
	for _, x := range d.R.Causes {
		d.Causes = append(d.Causes, web.Point{Label: x.Title, Value: float64(x.N)})
	}
	return c.Render("reports", "Reports", d)
}

func (h *handler) settingsForm(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", web.NewForm(map[string]string{"company": v.Company, "address": v.Address, "warn_days": fmt.Sprint(v.WarnDays),
		"expiry_days": fmt.Sprint(v.ExpiryDays), "statement": v.Statement, "password": web.Checked(v.Password)}))
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{
		Company:    f.Text("company", "Company", 100, false),
		Address:    f.Text("address", "Address", 300, false),
		WarnDays:   f.Int("warn_days", "Days on hold", 0, 3650, true),
		ExpiryDays: f.Int("expiry_days", "Days before expiry", 0, 3650, true),
		Statement:  f.Text("statement", "Statement", 500, true),
		Password:   f.Bool("password"),
	}
	if f.OK() {
		if err := h.svc.SaveSettings(c.Actor(), v); err != nil {
			return err
		}
		return c.Redirect("/settings", "ok", "Settings saved.")
	}
	return c.RenderInvalid("settings", "Settings", f)
}

func (h *handler) fileList(c *web.Ctx) error {
	check := c.Query("check") == "yes"
	rows, err := h.svc.Documents(c.Query("q"), check)
	if err != nil {
		return err
	}
	bad := 0
	for _, r := range rows {
		if r.Problem != "" {
			bad++
		}
	}
	items, pager := web.Paginate(c, rows, 50)
	return c.Render("files", "Files", struct {
		Q       string
		Rows    []domain.DocRow
		Pager   web.Pager
		Checked bool
		Total   int
		Bad     int
		Check   string
	}{c.Query("q"), items, pager, check, len(rows), bad, "/files?" + url.Values{"q": {c.Query("q")}, "check": {"yes"}}.Encode()})
}

func (h *handler) file(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, raw, err := h.svc.Document(id)
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", d.Type)
	c.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Name}))
	c.W.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	_, err = c.W.Write(raw)
	return err
}
