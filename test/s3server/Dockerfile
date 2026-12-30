# In-memory S3-compatible server for the end-to-end tests (see main.go).
# Build from the repository root: docker build -f test/s3server/Dockerfile .
FROM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY internal ./internal
COPY test/s3server ./test/s3server
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /s3server ./test/s3server

FROM debian:trixie-slim
COPY --from=build /s3server /usr/local/bin/s3server
USER 65534:65534
EXPOSE 9000
CMD ["s3server"]
