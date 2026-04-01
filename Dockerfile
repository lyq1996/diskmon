FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y smartmontools && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY diskmon .
COPY config.yaml.example config.yaml
EXPOSE 8080
ENTRYPOINT ["./diskmon"]
