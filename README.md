# ESD — Energy Storage Dispatch

Battery cabin inspection and maintenance dispatch system for the Ejina Banner
energy storage station. Manages the full lifecycle of daily cabin inspections,
equipment anomaly reporting, duty-chief confirmation, repair work orders, and
freeze control during black-start / grid-parallel switching.

## Architecture

```
cmd/server          — HTTP entry point, background workers, graceful shutdown
internal/config     — environment-driven configuration
internal/domain     — state machines: cabin permission mutex, inspection,
                      anomaly, repair (rules 1–5 encoded here)
internal/store      — thread-safe in-memory persistence
internal/notify     — outbox notifier with retry → degradation → recovery
internal/app        — application orchestration + escalation workers
internal/httpapi    — JSON HTTP API
```

## Business Rules Implemented

| # | Rule | Where |
|---|------|-------|
| 1 | Inspection must be filled before shift end; timeout auto-escalates to duty chief | `domain.InspectionTask.IsOverdue` + `app.EscalationWorker.checkInspections` |
| 2 | High-risk anomaly must be confirmed within 15 min; overdue escalates two levels up | `domain.Anomaly.IsConfirmOverdue` + `app.EscalationWorker.checkAnomalies` |
| 3 | Same cabin allows only one operator at a time; latecomers queue FIFO | `domain.Cabin.AcquirePermission` (channel-based mutex with wait queue) |
| 4 | Repair needs re-inspection pass + disposal photos before closure; fail → reopen | `domain.RepairOrder.Review` / `Complete` / `Reopen` |
| 5 | Notification fails → retry 3× → degrade to manual phone log → auto-recover | `notify.Notifier.Notify` / `RecoverPending` |

**Priority safety:** black-start and grid-parallel freeze blocks new permission
acquisition, wakes queued waiters with `ErrCabinFrozen`, and prevents data writes
(fill / complete) to avoid concurrent mis-switching.

## Quick Start

```bash
# Run directly
go run ./cmd/server

# Build and run
go build -o esd ./cmd/server && ./esd
```

The server listens on `:59317` by default. Override with `ESD_PORT=8080`.

## Docker

```bash
# Build (supports amd64 and arm64)
docker build -t esd .

# Run
docker run -p 59317:59317 esd

# Multi-arch build
docker buildx build --platform linux/amd64,linux/arm64 -t esd .
```

## API Endpoints

### Cabins
| Method | Path | Description |
|-------|------|-------------|
| POST | `/api/cabins` | Register a cabin `{id, zone}` |
| GET | `/api/cabins` | List all cabins |
| GET | `/api/cabins/{id}` | Get cabin state |
| POST | `/api/cabins/{id}/permission` | Acquire operation permission `{operator_id}` |
| DELETE | `/api/cabins/{id}/permission?operator_id=X` | Release permission |
| POST | `/api/cabins/{id}/freeze` | Freeze cabin `{reason: "black_start"\|"grid_parallel"}` |
| POST | `/api/cabins/{id}/unfreeze` | Unfreeze cabin |

### Inspections
| Method | Path | Description |
|-------|------|-------------|
| POST | `/api/inspections` | Assign inspection task `{cabin_id, zone, inspector_id}` |
| GET | `/api/inspections` | List inspections |
| POST | `/api/inspections/{id}/start` | Start inspection `{operator_id}` |
| POST | `/api/inspections/{id}/fill` | Fill results `{temperature, voltage, insulation, notes}` |

### Anomalies
| Method | Path | Description |
|-------|------|-------------|
| POST | `/api/anomalies` | Report anomaly `{cabin_id, inspection_id, reporter_id, type, description, high_risk}` |
| GET | `/api/anomalies` | List anomalies |
| POST | `/api/anomalies/{id}/confirm` | Confirm `{confirmer_id, level: "low"\|"medium"\|"high"}` |

### Repairs
| Method | Path | Description |
|-------|------|-------------|
| POST | `/api/repairs` | Dispatch repair `{anomaly_id}` |
| GET | `/api/repairs` | List repairs |
| POST | `/api/repairs/{id}/accept` | Accept `{engineer_id}` |
| POST | `/api/repairs/{id}/complete` | Complete `{photos: [...], disposal_note}` |
| POST | `/api/repairs/{id}/review` | Review `{reviewer_id, passed: bool}` |

### Diagnostics
| Method | Path | Description |
|-------|------|-------------|
| GET | `/api/notifications` | List all notification messages |
| POST | `/api/notifications/recover` | Retry pending/degraded notifications |
| GET | `/healthz` | Health check |

## Example Walkthrough

```bash
# 1. Register a cabin
curl -s -XPOST localhost:59317/api/cabins \
  -d '{"id":"C-01","zone":"north"}'

# 2. Acquire operation permission
curl -s -XPOST localhost:59317/api/cabins/C-01/permission \
  -d '{"operator_id":"insp-1"}'

# 3. Assign and start inspection
curl -s -XPOST localhost:59317/api/inspections \
  -d '{"cabin_id":"C-01","zone":"north","inspector_id":"insp-1"}'
curl -s -XPOST localhost:59317/api/inspections/<TASK_ID>/start \
  -d '{"operator_id":"insp-1"}'

# 4. Fill results
curl -s -XPOST localhost:59317/api/inspections/<TASK_ID>/fill \
  -d '{"temperature":78,"voltage":52,"insulation":3,"notes":"hot"}'

# 5. Release permission
curl -s -XDELETE "localhost:59317/api/cabins/C-01/permission?operator_id=insp-1"

# 6. Report high-risk anomaly
curl -s -XPOST localhost:59317/api/anomalies \
  -d '{"cabin_id":"C-01","inspection_id":"<TASK_ID>","reporter_id":"insp-1","type":"temperature","description":"overheating","high_risk":true}'

# 7. Confirm as high risk
curl -s -XPOST localhost:59317/api/anomalies/<ANOMALY_ID>/confirm \
  -d '{"confirmer_id":"chief","level":"high"}'

# 8. Dispatch and complete repair
curl -s -XPOST localhost:59317/api/repairs \
  -d '{"anomaly_id":"<ANOMALY_ID>"}'
curl -s -XPOST localhost:59317/api/repairs/<REPAIR_ID>/accept \
  -d '{"engineer_id":"eng-1"}'
curl -s -XPOST localhost:59317/api/repairs/<REPAIR_ID>/complete \
  -d '{"photos":["p1.jpg"],"disposal_note":"replaced cell"}'

# 9. Review and close
curl -s -XPOST localhost:59317/api/repairs/<REPAIR_ID>/review \
  -d '{"reviewer_id":"insp-1","passed":true}'

# 10. Freeze for black start
curl -s -XPOST localhost:59317/api/cabins/C-01/freeze \
  -d '{"reason":"black_start"}'
```

## Testing

```bash
go test -timeout=120s -count=1 ./...
```

Tests cover: normal happy-path workflow, error paths, state transitions,
permission mutex concurrency, freeze cancellation, notification retry /
degradation / recovery, inspection timeout escalation, and anomaly overdue
escalation. No external services required.
