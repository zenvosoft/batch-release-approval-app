package handlers

import (
	"fmt"

	"zenvosoft.com/batch-release-approval-app/internal/domain"
	"zenvosoft.com/batch-release-approval-app/internal/platform/web"
)

func (h *handler) productList(c *web.Ctx) error {
	q := c.Query("q")
	list, err := h.svc.Products(q, false)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 50)
	return c.Render("products", "Products", struct {
		Q     string
		Rows  []domain.ProductRow
		Pager web.Pager
	}{q, items, pager})
}

type productForm struct {
	F  *web.Form
	ID int64
}

func (h *handler) productNew(c *web.Ctx) error {
	return c.Render("product_form", "Add product", productForm{F: web.NewForm(map[string]string{"approvals": "1", "hold_hours": "0", "shelf_days": "0", "min_life_days": "0"})})
}

func (h *handler) productEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ProductDetail(id)
	if err != nil {
		return err
	}
	p := v.Product
	return c.Render("product_form", "Edit product", productForm{web.NewForm(map[string]string{"code": p.Code, "name": p.Name, "unit": p.Unit, "shelf_days": fmt.Sprint(p.ShelfDays),
		"approvals": fmt.Sprint(p.Rules.Approvals), "hold_hours": fmt.Sprint(p.Rules.HoldHours), "min_life_days": fmt.Sprint(p.Rules.MinLifeDays),
		"conditional": web.Checked(p.Rules.Conditional), "active": web.Checked(p.Active)}), id})
}

func (h *handler) productSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	p := domain.Product{
		Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 100, true), Unit: f.Text("unit", "Unit", 20, true),
		ShelfDays: f.Int("shelf_days", "Shelf life", 0, 36500, false), Active: f.Bool("active"),
		Rules: domain.Rules{Approvals: f.Int("approvals", "Signatures", 1, 2, true), HoldHours: f.Int("hold_hours", "Shortest hold", 0, 100000, false),
			MinLifeDays: f.Int("min_life_days", "Shelf life left", 0, 36500, false), Conditional: f.Bool("conditional")},
	}
	p.ID = id
	if f.OK() {
		saved, err := h.svc.SaveProduct(c.Actor(), p)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/products/%d", saved), "ok", "Product saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("product_form", "Product", productForm{f, id})
}

var kindOptions = []web.Option{
	{Value: domain.KindConfirm, Label: "Check: meets it or not"},
	{Value: domain.KindNumber, Label: "Value with limits"},
	{Value: domain.KindDocument, Label: "Document with number or file"},
}

func (h *handler) productShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ProductDetail(id)
	if err != nil {
		return err
	}
	return c.Render("product", v.Product.Label(), struct {
		domain.ProductView
		F     *web.Form
		Kinds []web.Option
	}{v, web.NewForm(nil), kindOptions})
}

func (h *handler) planSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	r := domain.Requirement{
		Title: f.Text("title", "Requirement", 100, true), Kind: f.Choice("kind", "Kind", kindOptions, true), Unit: f.Text("unit", "Unit", 20, false),
		HasMin: f.Get("min") != "", Min: f.Float("min", "Lower limit", -1e12, 1e12, false),
		HasMax: f.Get("max") != "", Max: f.Float("max", "Upper limit", -1e12, 1e12, false),
		NeedFile: f.Bool("need_file"), Late: f.Bool("late"),
	}
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.SavePlanItem(c.Actor(), id, r); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/products/%d", id), "ok", "Requirement saved. It counts for batches registered from now on.")
}

func (h *handler) planDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	product, err := h.svc.DeletePlanItem(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/products/%d", product), "ok", "Requirement removed. Batches that are registered keep it.")
}
