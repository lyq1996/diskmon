# ---- build stage ----
FROM golang:1.25-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /diskmon .

# ---- runtime stage ----
FROM debian:bookworm-slim
RUN apt-get update \
	&& apt-get install -y --no-install-recommends ca-certificates smartmontools \
	&& update-ca-certificates \
	&& rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=builder /diskmon .
COPY config.yaml.example config.yaml
EXPOSE 8080
ENTRYPOINT ["./diskmon"]
