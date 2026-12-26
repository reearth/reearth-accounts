FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TAG=release
ARG VERSION

RUN apk add --update --no-cache git ca-certificates build-base

WORKDIR /reearth-accounts-api

COPY go.mod go.sum main.go /reearth-accounts-api/
RUN go mod download

COPY cmd/ /reearth-accounts-api/cmd/
COPY docs/ /reearth-accounts-api/docs/
COPY pkg/ /reearth-accounts-api/pkg/
COPY internal/ /reearth-accounts-api/internal/

RUN CGO_ENABLED=0 go build -o reearth-accounts-api -tags "${TAG}" "-ldflags=-X main.version=${VERSION} -s -w -buildid=" -trimpath ./cmd/reearth-accounts

FROM scratch

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /reearth-accounts-api/reearth-accounts-api /reearth-accounts-api/reearth-accounts-api

WORKDIR /reearth-accounts-api

CMD ["./reearth-accounts-api"]
