# The binary of a chain built on the IT Kamianets Chain Framework, in a small
# image for localnet.sh. The build context is the chain repository:
#
#   docker build -f localnet/Dockerfile --build-arg BINARY=demod -t demod-localnet ~/chain/blockchain-constructor-chain
#
# BINARY is the binary name; MAIN is its main package (./cmd/<binary> in chains
# made by Ignite or the constructor). The binary is also installed as "chaind",
# the entrypoint, so the same image works for any chain.
ARG GO_VERSION=1.27

FROM golang:${GO_VERSION}-trixie AS build
ARG BINARY=demod
ARG MAIN=./cmd/${BINARY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -mod=readonly -o /out/chaind "${MAIN}"

FROM debian:trixie-slim
ARG BINARY=demod
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl jq \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/chaind /usr/local/bin/chaind
RUN ln -s /usr/local/bin/chaind "/usr/local/bin/${BINARY}"
# p2p, rpc, rest, grpc, prometheus
EXPOSE 26656 26657 1317 9090 26660
ENTRYPOINT ["chaind"]
CMD ["version"]
