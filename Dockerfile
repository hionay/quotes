FROM --platform=$BUILDPLATFORM golang:1.27 AS builder
ARG TARGETARCH
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-w -s" \
    -o ./quotes .
RUN mkdir /app/data

FROM gcr.io/distroless/static-debian13
WORKDIR /
COPY --from=builder /app/quotes /
COPY --from=builder /app/templates /templates
COPY --from=builder /app/static /static
COPY --from=builder --chown=nonroot:nonroot /app/data /data
ENV DB_PATH=/data/quotes.db
USER nonroot:nonroot
ENTRYPOINT ["/quotes"]
