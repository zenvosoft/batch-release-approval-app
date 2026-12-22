# Batch Release Approval App

Keeps every finished batch on hold until its evidence is complete, its deviations are assessed and an independent person in quality has signed it off. The warehouse and other systems can ask whether a lot may leave.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run through its pages, forms, file uploads and API with test data, plus unit tests of the shipping rules. It has not been used in production, and labels were not tested on a real label printer or scanner.

## Features

- **On hold from the start.** A registered batch gets the release requirements of its product: checks, values with limits, and documents with a number or a file.
- **Evidence** with name, time and attached PDF, PNG or JPEG. Evidence that does not meet a requirement opens a deviation by itself.
- **Deviations** in three severities. The person who raised one cannot close it, and a critical one cannot be accepted.
- **Decision** with the password as signature: release, release with a condition, reject. One or two signatures, set for each product.
- **Independent:** whoever entered evidence for a batch cannot decide about it. If anything changes after the first signature, that signature is dropped.
- **Conditional release** with a last day and, if needed, one recipient. After that day nothing may leave.
- **Split** a batch to reject only the part that is concerned. The deviation goes with that part.
- **Block** a released batch at any time. A new major or critical deviation does it automatically. The page shows who received how much and what came back.
- **Shipments** are refused unless the batch is released, not expired and in stock.
- **Status label** with barcode, **release certificate**, overview of what waits, reports, CSV export and a JSON API.

## How it works

1. Quality adds a product with its release requirements and the number of signatures.
2. Production registers the batch. It is on hold. Print the label and put it on the pallets.
3. Production, the laboratory or another system enters the evidence.
4. Quality assesses the deviations. The batch page lists what is still missing.
5. Quality signs. The warehouse books what leaves.

## Rules and formulas

- A full release needs: every requirement met, accepted or not applicable; no open and no "not acceptable" deviation; the shortest hold over; the shelf life not ended and enough of it left.
- A conditional release may leave open only the requirements marked "may follow" and minor deviations.
- Expiry = day of production + shelf life, unless you enter another day. The last day still counts.
- In stock = quantity − shipped. Goods that came back are counted separately and are not added to the stock that may leave.
- A batch keeps the requirements, signatures and hold time that its product had on the day of registration.
- Evidence can be cleared with a reason while the batch is on hold or blocked. Nobody can clear their own evidence that failed.
- Splitting copies the evidence. A requirement that was not met always concerns both parts.
- Blocking needs one person. A release after a block needs a reason and all signatures again.
- A rejection can be taken back until the disposal is recorded.
- Right first time = released without any deviation ÷ (released + rejected) × 100. Time to release = first release − production.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8054 and enter the setup code printed in the terminal. Add at least two people in quality and one in production, because nobody decides about their own evidence. Then write the statement of the release certificate under Settings.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8054` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

**Backup:** the backup in the administration menu holds the records, but not the attached files. Save the folder `evidence` inside the data folder as well. To restore, put both back. "Check every file" on the page Files then shows whether a file is missing or damaged.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Overview | `/dashboard` | Viewer |
| Batches | `/batches` | Viewer |
| Deviations | `/deviations` | Viewer |
| Shipments | `/shipments` | Viewer |
| Products | `/products` | Viewer |
| Files | `/files` | Viewer |
| Reports | `/reports` | Viewer |
| Settings | `/settings` | Quality |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Viewer | see batches, deviations, shipments, files and reports |
| Production and warehouse | also register and move batches, enter evidence, report deviations, book shipments and returns |
| Quality | also products and requirements, assessments, decisions, splits, disposals, settings |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens. Decisions are not possible through the API: a person has to sign.

    TOKEN=...
    BASE=http://127.0.0.1:8054/api/v1

    # may this lot leave? see may_ship and reason
    curl $BASE/batches/GEL/L240 -H "Authorization: Bearer $TOKEN"

    # everything that may leave and is in stock; ?status=hold for another list
    curl $BASE/batches -H "Authorization: Bearer $TOKEN"

    # register a batch
    curl -X POST $BASE/batches -H "Authorization: Bearer $TOKEN" \
      -d '{"product":"GEL","lot":"L240","quantity":1000,"made_at":"2026-12-22T08:00:00Z","order":"PO-7"}'

    # evidence from the laboratory: value for a number, pass for a check or document
    curl -X POST $BASE/batches/GEL/L240/evidence -H "Authorization: Bearer $TOKEN" \
      -d '{"requirement":"Assay","value":99.4,"reference":"LAB-7"}'

    # stop a batch, also one that is released
    curl -X POST $BASE/batches/GEL/L240/deviations -H "Authorization: Bearer $TOKEN" \
      -d '{"severity":"major","title":"Wrong leaflet","detail":"Alarm of line 2"}'

    # book a shipment; 422 means that the goods must stay
    curl -X POST $BASE/batches/GEL/L240/shipments -H "Authorization: Bearer $TOKEN" \
      -d '{"quantity":100,"recipient":"Shop","reference":"DN-1"}'

A second shipment of a lot with the same reference is refused, so a repeated call does not book twice.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/batches` | Viewer |
| POST | `/api/v1/batches` | Production and warehouse |
| GET | `/api/v1/batches/{product}/{lot}` | Viewer |
| POST | `/api/v1/batches/{product}/{lot}/evidence` | Production and warehouse |
| POST | `/api/v1/batches/{product}/{lot}/deviations` | Production and warehouse |
| POST | `/api/v1/batches/{product}/{lot}/shipments` | Production and warehouse |
<!-- /endpoints -->

## Limits

- The program knows and says what may leave. It does not lock a door or stop a truck: the warehouse has to ask it, on the page or through the API.
- The signature is the name of the user with the password entered again. It is not a certified electronic signature, and the program is not validated for rules such as EU GMP or 21 CFR Part 11. Who may release a batch is set by the law of your trade.
- No recall messages. It lists the recipients that were booked here, not their customers.
- No stock keeping by pallet or place, and no connection to scales or laboratory instruments.
- Corrective actions after a deviation are not followed up.
- No email messages. Files are at most 10 MB each.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
