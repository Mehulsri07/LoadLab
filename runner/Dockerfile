FROM golang:1.24-alpine AS builder
WORKDIR /app
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -o runner .

FROM grafana/k6:1.7.1 AS k6

FROM alpine:3.21
COPY --from=k6 /usr/bin/k6 /usr/bin/k6
COPY --from=builder /app/runner /usr/bin/runner
# The summary file goes to /tmp; scripts are mounted read-only at /scripts
USER nobody
ENV HOME=/tmp
EXPOSE 4000
CMD ["runner"]
