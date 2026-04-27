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

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8080` | Server port |
| `DATABASE_URL` | `postgres://...localhost` | PostgreSQL connection string |
| `REDIS_URL` | `redis://localhost:6379/0` | Redis connection string |
| `JWT_SECRET` | dev default | JWT signing secret |
| `JWT_EXPIRY_SECS` | `86400` | Token expiry in seconds |
| `SMS_PROVIDER` | `mock` | SMS provider (mock/twilio) |
| `OCR_PROVIDER` | `mock` | OCR provider (mock/mindee/google) |
| `MAPS_PROVIDER` | `nominatim` | Maps provider |
| `MAPS_API_KEY` | - | Maps API key |
| `ENVIRONMENT` | `development` | Environment name |
| `ALLOWED_ORIGINS` | `*` | CORS origins |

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
