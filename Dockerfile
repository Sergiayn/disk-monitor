FROM golang:1.24-alpine

WORKDIR /src

ENV CGO_ENABLED=0 \
    GOOS=windows \
    GOARCH=amd64 \
    APP_NAME=disk-monitor \
    APP_VERSION=0.4.0-stage4

# Cache Go module dependencies
COPY go.mod go.sum* ./
RUN go mod download

# Copy sources so the image works both standalone and with a live /src bind mount
COPY . .

# Compile windows/amd64 standalone GUI binary (no console window) into /out
CMD ["sh", "-c", "mkdir -p /out && BUILD_TIME=$(date -u +%Y-%m-%dT%H:%M:%SZ) && go build -trimpath -ldflags=\"-s -w -H=windowsgui -X main.version=${APP_VERSION} -X main.buildTime=${BUILD_TIME}\" -o /out/${APP_NAME}.exe ./cmd/disk-monitor && ls -lh /out/${APP_NAME}.exe"]
