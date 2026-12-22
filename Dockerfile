# Build from source by default. "make image" can use the host Go module cache.
ARG BUILD=source
FROM golang:1.27-alpine AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ark ./cmd/ark

FROM scratch AS local
COPY bin/ark-linux /out/ark

FROM ${BUILD} AS artifact
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
WORKDIR /app
RUN mkdir data && chown 10001:10001 data
COPY --from=artifact --chmod=0755 /out/ark /app/ark
USER 10001:10001
ENV ARK_ADDR=0.0.0.0:18086
EXPOSE 18086
ENTRYPOINT ["/app/ark"]
