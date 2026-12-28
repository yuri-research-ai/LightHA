FROM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
ENV CGO_ENABLED=0
RUN --mount=type=cache,target=/root/.cache/go-build go test -mod=readonly ./... && \
    go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/lightha . && \
    go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/sim ./cmd/sim && mkdir /out/data

FROM scratch AS simulator
COPY --from=build /out/sim /sim
USER 10001:10001
ENTRYPOINT ["/sim"]

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=10001:10001 /out/data /data
COPY --from=build /out/lightha /lightha
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=10s CMD ["/lightha","health"]
ENTRYPOINT ["/lightha"]
