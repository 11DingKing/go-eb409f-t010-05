# syntax=docker/dockerfile:1
FROM golang:1.26 AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -ldflags="-s -w" -trimpath -o /out/esd ./cmd/server

FROM scratch AS runtime
COPY --from=builder /out/esd /esd
EXPOSE 59317
ENTRYPOINT ["/esd"]
