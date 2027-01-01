# Both stages stand on the same Alpine: a server built on a newer one can need
# what an older one doesn't have. Alpine supports each version for about two
# years; docs/DOCKER.md has the dates and how to move to the next.

# ---- builder ----
FROM golang:1.26.12-alpine3.25 AS builder
RUN apk add --no-cache gcc musl-dev linux-headers
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
# The commit this is built from, for the link to its code on the status page.
ARG COMMIT=
RUN CGO_ENABLED=1 GOOS=linux go build \
    -trimpath -ldflags="-s -w -X github.com/rthaines211/gutter-server/server/admin.Version=${VERSION} -X github.com/rthaines211/gutter-server/server/admin.Commit=${COMMIT}" \
    -o /out/gutter .
RUN go run ./cmd/licenses -commit "${COMMIT}" /out/LICENSES.txt

# ---- runtime ----
FROM alpine:3.25
RUN apk add --no-cache ca-certificates tzdata tesseract-ocr tesseract-ocr-data-eng
WORKDIR /data
VOLUME /data
COPY --from=builder /out/gutter /usr/local/bin/gutter
COPY --from=builder /out/LICENSES.txt /usr/share/licenses/gutter/LICENSES.txt
COPY scripts/alpine-packages.sh /tmp/
RUN sh /tmp/alpine-packages.sh >> /usr/share/licenses/gutter/LICENSES.txt && rm /tmp/alpine-packages.sh
EXPOSE 8081
# On the port the server really has, also when config.yaml names another.
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s --retries=3 \
  CMD gutter -config /data/config.yaml -health || exit 1
# It starts with full rights and goes on as the user of PUID and PGID, when those
# are set: docs/DOCKER.md.
ENTRYPOINT ["gutter", "-config", "/data/config.yaml"]
