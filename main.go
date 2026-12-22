// Command batch-release-approval-app keeps finished batches on hold until the
// quality department releases them.
package main

import (
	"log"
	"os"
	"path/filepath"

	"zenvosoft.com/batch-release-approval-app/internal/domain"
	"zenvosoft.com/batch-release-approval-app/internal/files"
	"zenvosoft.com/batch-release-approval-app/internal/handlers"
	"zenvosoft.com/batch-release-approval-app/internal/platform/auth"
	"zenvosoft.com/batch-release-approval-app/internal/platform/web"
	"zenvosoft.com/batch-release-approval-app/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Batch Release Approval App",
		Tagline: "Product stays on hold until quality signs it off",
		Accent:  "#0f766e",
		Port:    8054,
		RoleNames: map[string]string{
			auth.Viewer:     "Viewer",
			auth.Operator:   "Production and warehouse",
			auth.Supervisor: "Quality",
		},
		Nav: []web.NavItem{
			{Label: "Overview", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Batches", Path: "/batches", Role: auth.Viewer},
			{Label: "Deviations", Path: "/deviations", Role: auth.Viewer},
			{Label: "Shipments", Path: "/shipments", Role: auth.Viewer},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Files", Path: "/files", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	data := os.Getenv("DATA_DIR")
	if data == "" {
		data = "data"
	}
	svc := domain.New(app.DB, app.Audit, files.New(filepath.Join(data, "evidence")))
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
