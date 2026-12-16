# Stage 1: build with the full Go toolchain (~800 MB image, thrown away).
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO_ENABLED=0 -> static binaries that need no C libraries at runtime.
RUN CGO_ENABLED=0 go build -o /out/backend ./cmd/backend \
 && CGO_ENABLED=0 go build -o /out/lb ./cmd/lb \
 && CGO_ENABLED=0 go build -o /out/status ./cmd/status \
 && CGO_ENABLED=0 go build -o /out/loadgen ./cmd/loadgen

# Stage 2: tiny runtime image with only the binaries.
# alpine (not scratch) so we keep a shell for debugging.
FROM alpine:3.21
COPY --from=build /out/ /app/
