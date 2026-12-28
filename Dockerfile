# Copyright 2026 horusdb
# SPDX-License-Identifier: Apache-2.0

# The operator's image: one binary (manager, node-init, agent).
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/horus-operator ./cmd/horus-operator

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/horus-operator /usr/local/bin/horus-operator
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/horus-operator"]
