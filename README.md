# Wasselni Backend

Go API server for the Wasselni ride-hailing platform (Algeria).

## Architecture

- **Go** with [chi](https://github.com/go-chi/chi) router
- **PostgreSQL** + PostGIS for persistent storage and geospatial queries
- **Redis** for caching, pub/sub, and ride queue matching
- **WebSocket** for real-time ride updates, chat, and price negotiation
- **WebRTC signaling** for in-app voice calls
- **JWT** authentication with OTP-based phone auth

## Quick Start

```bash
# Start all services (Postgres, Redis, API)
docker-compose up --build

# API available at http://localhost:8080
# Health check: GET http://localhost:8080/health
```

## Development

```bash
# Install Go 1.22+
# Start Postgres and Redis locally, then:
export DATABASE_URL="postgres://wasselni:wasselni@localhost:5432/wasselni?sslmode=disable"
export REDIS_URL="redis://localhost:6379/0"
export JWT_SECRET="dev-secret"

go run ./cmd/api
```

## Environment Variables

Copy `.env.example` to `.env` and fill in values. Key variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8080` | Server port |
| `DATABASE_URL` | `postgres://...localhost` | PostgreSQL connection string |
| `REDIS_URL` | `redis://localhost:6379/0` | Redis connection string |
| `JWT_SECRET` | dev default | **Change in production** |
| `JWT_EXPIRY_SECS` | `86400` | Token expiry (seconds) |
| `SMS_PROVIDER` | `mock` | `mock` \| `smssak` |
| `SMS_API_KEY` | - | API key for SMS provider |
| `OCR_PROVIDER` | `mock` | `mock` \| `mindee` \| `google` |
| `OCR_API_KEY` | - | API key for OCR provider |
| `MAPS_PROVIDER` | `nominatim` | `nominatim` \| `google` |
| `ORS_API_KEY` | - | OpenRouteService — turn-by-turn routing |
| `TURN_SERVER` | Google STUN | STUN/TURN URI for WebRTC |
| `TURN_USER` | - | TURN username |
| `TURN_PASSWORD` | - | TURN credential |
| `ENVIRONMENT` | `development` | `development` \| `production` |
| `ALLOWED_ORIGINS` | `*` | Comma-separated CORS origins |
| `MAX_UPLOAD_SIZE_MB` | `10` | Max document upload size |
| `SKIP_VERIFICATION` | `false` | Auto-approve drivers (dev only) |
| `ADMIN_BOOTSTRAP_EMAIL` | - | Creates first admin on startup |
| `ADMIN_BOOTSTRAP_PASSWORD` | - | Password for bootstrap admin |
| `SENTRY_DSN` | - | Optional Sentry error tracking DSN |

## API Endpoints

### Auth
- `POST /api/v1/auth/phone/send` - Send OTP
- `POST /api/v1/auth/phone/verify` - Verify OTP & get tokens

### Rides
- `POST /api/v1/rides/estimate` - Get price estimates
- `POST /api/v1/rides` - Create ride
- `POST /api/v1/rides/:id/accept` - Driver accepts ride
- `POST /api/v1/rides/:id/counter` - Driver counter-offer
- `POST /api/v1/rides/:id/offers/:offerId/accept` - Accept counter-offer
- `PUT /api/v1/rides/:id/price` - Update rider price
- `POST /api/v1/rides/:id/complete` - Complete ride
- `DELETE /api/v1/rides/:id` - Cancel ride

### Communication
- `POST /api/v1/rides/:id/messages` - Send chat message
- `GET /api/v1/rides/:id/messages` - Get chat history
- `POST /api/v1/rides/:id/call/signal` - WebRTC signaling
- `GET /api/v1/webrtc/ice-servers` - Get ICE servers

### Ratings
- `POST /api/v1/rides/:id/rate` - Rate ride
- `GET /api/v1/ratings/compliments` - Get compliment options

### Reports
- `POST /api/v1/reports` - Create report
- `GET /api/v1/reports` - List reports

### Documents (Driver OCR)
- `POST /api/v1/driver/documents/verify` - Upload & verify document
- `GET /api/v1/driver/documents` - Get driver documents

### Locations
- `GET /api/v1/locations/search?q=...` - Search places
- `GET /api/v1/locations/reverse?lat=...&lng=...` - Reverse geocode
- `GET /api/v1/locations/saved` - Get saved locations
- `POST /api/v1/locations/saved` - Save a location

### WebSocket
- `GET /api/v1/ws` - Real-time connection (requires auth token)

### Notifications
- `POST /api/v1/notifications/push-token` - Register push token
- `GET /api/v1/notifications/preferences` - Get notification preferences
- `PUT /api/v1/notifications/preferences` - Update notification preferences

### Admin (JWT required — admin role)
- `POST /api/v1/admin/login` - Admin login
- `GET /api/v1/admin/drivers` - List all drivers
- `GET /api/v1/admin/drivers/:id` - Get driver detail
- `PATCH /api/v1/admin/drivers/:id/verification` - Approve / reject / flag driver
- `GET /api/v1/admin/users` - List all users
- `GET /api/v1/admin/users/:id` - Get user detail
- `GET /api/v1/admin/rides` - List all rides
- `GET /api/v1/admin/rides/:id` - Get ride detail
- `GET /api/v1/admin/reports` - List reports
- `GET /api/v1/admin/reports/:id` - Get report
- `PUT /api/v1/admin/reports/:id/resolve` - Resolve report
- `GET /api/v1/admin/revenue` - Revenue metrics (`?period=7d|30d|ytd`)
- `GET /api/v1/admin/transactions` - Paginated transaction list
- `GET /api/v1/admin/audit` - Audit log (`?limit=&offset=&q=&entity=`)
- `GET /api/v1/admin/settings` - Platform settings
- `PATCH /api/v1/admin/settings` - Update platform settings
- `GET /api/v1/admin/profile` - Admin profile
- `PATCH /api/v1/admin/profile` - Update admin profile
- `POST /api/v1/admin/change-password` - Change admin password
- `GET /api/v1/admin/safety/incidents` - Safety incidents
- `GET /api/v1/admin/safety/anomalies` - Route anomalies
- `PUT /api/v1/admin/safety/incidents/:id/resolve` - Resolve incident

## Migrations

SQL migration files live in `migrations/`. They run **automatically on startup** via `database.RunMigrations()`. No manual `migrate` command needed.

```
001_initial.up.sql
002_ride_enhancements.up.sql
003_safety.up.sql
004_admin.up.sql
005_notifications.up.sql
006_platform_settings.up.sql
007_audit_logs.up.sql
```
