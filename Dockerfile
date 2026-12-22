# Multi-stage build for the Spell binary and embedded web app.
# The image serves the read-only web app; cast is disabled without an API key.

FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/spell ./cmd/spell

FROM alpine:3.21
# Run as an unprivileged user; the spellbook cache lives in the home directory.
RUN addgroup -S spell && adduser -S -G spell spell
COPY --from=build /out/spell /usr/local/bin/spell
USER spell
ENV HOME=/home/spell
EXPOSE 7777
ENTRYPOINT ["/usr/local/bin/spell"]
CMD ["web", "--addr", "0.0.0.0:7777"]
