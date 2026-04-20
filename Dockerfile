# syntax=docker/dockerfile:1.6
#
# One Dockerfile, six binaries. The BIN build arg selects which cmd/ to build.
# Example:
#   docker build --build-arg BIN=supervisor -t k8s-mas-supervisor .

FROM golang:1.22-alpine AS build
ARG BIN=supervisor
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum* ./
RUN go mod download || true
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/${BIN} ./cmd/${BIN}

FROM gcr.io/distroless/static:nonroot
ARG BIN=supervisor
COPY --from=build /out/${BIN} /app/bin
USER nonroot:nonroot
ENTRYPOINT ["/app/bin"]
