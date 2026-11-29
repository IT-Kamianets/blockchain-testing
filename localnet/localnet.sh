#!/usr/bin/env bash
# A local network of several validators of one chain binary, in Docker.
#
#   localnet/localnet.sh build    build the chain image from CHAIN_DIR
#   localnet/localnet.sh init     validator homes, a genesis from their gentxs, compose.yml
#   localnet/localnet.sh up       start the validators (docker compose up -d)
#   localnet/localnet.sh status   the block height of every validator
#   localnet/localnet.sh logs     follow the logs
#   localnet/localnet.sh down     stop the validators, keep the data
#   localnet/localnet.sh clean    stop and remove OUT
#   localnet/localnet.sh start    build, init and up
#
# Environment (defaults in brackets):
#   CHAIN_DIR       the chain repository, the build context [.]
#   BINARY          the chain binary [demod]
#   MAIN            its main package [./cmd/$BINARY]
#   DENOM           the native coin, base denom [stake]
#   CHAIN_ID        [localnet-1]
#   VALIDATORS      the number of validators [3]
#   OUT             where homes, genesis and compose.yml go [./localnet-data]
#   IMAGE           the image tag [$BINARY-localnet]
#   ACCOUNT_COINS   the balance of every validator and of the "user" account, in DENOM [1000000000000]
#   STAKE           the self-delegation of every validator, in DENOM [100000000000]
#   MIN_GAS_PRICES  [0$DENOM]
#   SUBNET          the first three octets of the Docker network [172.30.42]
#   BIN             a chain binary on this machine: init runs it instead of the image,
#                   so the genesis can be made without Docker
#
# Validator i listens on 127.0.0.1: RPC 26657+i, REST 1317+i, gRPC 9090+i.
# Keys use the test keyring: this network is for development only.
set -euo pipefail

CHAIN_DIR=${CHAIN_DIR:-.}
BINARY=${BINARY:-demod}
MAIN=${MAIN:-./cmd/$BINARY}
DENOM=${DENOM:-stake}
CHAIN_ID=${CHAIN_ID:-localnet-1}
VALIDATORS=${VALIDATORS:-3}
OUT=${OUT:-./localnet-data}
IMAGE=${IMAGE:-$BINARY-localnet}
ACCOUNT_COINS=${ACCOUNT_COINS:-1000000000000}
STAKE=${STAKE:-100000000000}
MIN_GAS_PRICES=${MIN_GAS_PRICES:-0$DENOM}
SUBNET=${SUBNET:-172.30.42}
BIN=${BIN:-}

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
MARKER=.chaintest-localnet

die() { echo "localnet: $*" >&2; exit 1; }

case "$VALIDATORS" in
  '' | *[!0-9]*) die "VALIDATORS must be a number, not '$VALIDATORS'" ;;
esac
[ "$VALIDATORS" -ge 1 ] && [ "$VALIDATORS" -le 50 ] || die "VALIDATORS must be 1 to 50"

out_abs() {
  mkdir -p "$OUT"
  (cd "$OUT" && pwd)
}

# chain runs the chain binary: the local BIN, or the image with OUT mounted
# at /localnet and the files owned by the current user.
chain() {
  if [ -n "$BIN" ]; then
    "$BIN" "$@"
  else
    docker run --rm --user "$(id -u):$(id -g)" -v "$(out_abs):/localnet" "$IMAGE" "$@"
  fi
}

# home is the home of validator i as the chain binary sees it.
home() {
  if [ -n "$BIN" ]; then
    echo "$(out_abs)/node$1"
  else
    echo "/localnet/node$1"
  fi
}

ip_of() { echo "$SUBNET.$((10 + $1))"; }

# edit applies a sed script to a file in place, with GNU and BSD sed.
edit() {
  sed -e "$2" "$1" >"$1.tmp" && mv "$1.tmp" "$1"
}

# expect fails when a file has no line matching a pattern: a config edit
# that matched nothing would otherwise go unnoticed.
expect() {
  grep -q -- "$2" "$1" || die "$1: expected a line matching '$2' after the edit"
}

compose() {
  [ -f "$OUT/compose.yml" ] || die "no $OUT/compose.yml: run init first"
  docker compose -f "$OUT/compose.yml" "$@"
}

cmd_build() {
  [ -f "$CHAIN_DIR/go.mod" ] || die "CHAIN_DIR=$CHAIN_DIR is not a Go module"
  docker build -f "$HERE/Dockerfile" --build-arg "BINARY=$BINARY" --build-arg "MAIN=$MAIN" -t "$IMAGE" "$CHAIN_DIR"
}

# logged runs the chain binary with its output in OUT/init.log, and stops
# with the end of that log when it fails.
logged() {
  local log
  log="$(out_abs)/init.log"
  echo "$ $*" >>"$log"
  chain "$@" >>"$log" 2>&1 || { tail -n 20 "$log" >&2; die "failed: $1 $2 (log: $OUT/init.log)"; }
}

cmd_init() {
  if [ -n "$BIN" ]; then
    command -v "$BIN" >/dev/null || die "BIN=$BIN is not a command"
  else
    command -v docker >/dev/null || die "docker is not installed; set BIN to a local chain binary to make the genesis without Docker"
    docker image inspect "$IMAGE" >/dev/null 2>&1 || die "no image $IMAGE: run build first"
  fi
  if [ -e "$OUT/$MARKER" ]; then
    die "$OUT already holds a local network: run clean first"
  fi
  if [ -d "$OUT" ] && [ -n "$(ls -A "$OUT")" ]; then
    die "$OUT is not empty and was not made by this script"
  fi
  mkdir -p "$OUT"
  : >"$OUT/$MARKER"
  local root i n
  root=$(out_abs)
  n=$VALIDATORS

  # 1. A home and an operator key for every validator.
  for ((i = 0; i < n; i++)); do
    logged init "node$i" --chain-id "$CHAIN_ID" --home "$(home "$i")"
    chain keys add validator --keyring-backend test --output json --home "$(home "$i")" \
      >"$root/node$i/validator-key.json" 2>>"$root/init.log" || die "keys add for node$i failed (log: $OUT/init.log)"
  done
  chain keys add user --keyring-backend test --output json --home "$(home 0)" \
    >"$root/user-key.json" 2>>"$root/init.log" || die "keys add for user failed (log: $OUT/init.log)"

  # 2. The genesis of node0: the native coin everywhere the default genesis
  #    says "stake" (bond denom, staking key rotation fee, mint, gov deposits),
  #    and the funded accounts.
  local genesis=$root/node0/config/genesis.json
  if [ "$DENOM" != stake ]; then
    edit "$genesis" "s/\"stake\"/\"$DENOM\"/g"
  fi
  local addr
  for ((i = 0; i < n; i++)); do
    addr=$(chain keys show validator -a --keyring-backend test --home "$(home "$i")")
    logged genesis add-genesis-account "$addr" "$ACCOUNT_COINS$DENOM" --home "$(home 0)"
  done
  addr=$(chain keys show user -a --keyring-backend test --home "$(home 0)")
  logged genesis add-genesis-account "$addr" "$ACCOUNT_COINS$DENOM" --home "$(home 0)"

  # 3. Every validator signs its gentx against that genesis; node0 collects them.
  for ((i = 0; i < n; i++)); do
    [ "$i" -eq 0 ] || cp "$genesis" "$root/node$i/config/genesis.json"
    mkdir -p "$root/node$i/config/gentx"
    logged genesis gentx validator "$STAKE$DENOM" --chain-id "$CHAIN_ID" --moniker "node$i" \
      --ip "$(ip_of "$i")" --keyring-backend test --home "$(home "$i")" \
      --output-document "$(home "$i")/config/gentx/gentx-node$i.json"
    [ "$i" -eq 0 ] || cp "$root/node$i/config/gentx/gentx-node$i.json" "$root/node0/config/gentx/"
  done
  logged genesis collect-gentxs --home "$(home 0)"
  logged genesis validate "$(home 0)/config/genesis.json" --home "$(home 0)"
  if command -v jq >/dev/null; then
    local bond rotation
    bond=$(jq -r '.app_state.staking.params.bond_denom' "$genesis")
    rotation=$(jq -r '.app_state.staking.params.key_rotation_fee.denom // empty' "$genesis")
    [ "$bond" = "$DENOM" ] || die "the bond denom is $bond, not $DENOM"
    [ -z "$rotation" ] || [ "$rotation" = "$DENOM" ] || die "the staking key rotation fee is in $rotation, not $DENOM"
    [ "$(jq '.app_state.genutil.gen_txs | length' "$genesis")" -eq "$n" ] || die "the genesis does not hold $n gentxs"
  fi
  for ((i = 1; i < n; i++)); do
    cp "$genesis" "$root/node$i/config/genesis.json"
  done

  # 4. Node configs: listen on all interfaces inside the container, peer
  #    with every other validator on the Docker network.
  local ids=() peers j
  for ((i = 0; i < n; i++)); do
    ids[i]=$(chain comet show-node-id --home "$(home "$i")")
  done
  for ((i = 0; i < n; i++)); do
    peers=""
    for ((j = 0; j < n; j++)); do
      [ "$j" -eq "$i" ] || peers="$peers${peers:+,}${ids[j]}@$(ip_of "$j"):26656"
    done
    local config=$root/node$i/config/config.toml app=$root/node$i/config/app.toml
    edit "$config" "/^\[rpc\]/,/^\[/ s|^laddr = .*|laddr = \"tcp://0.0.0.0:26657\"|"
    edit "$config" "/^\[rpc\]/,/^\[/ s|^cors_allowed_origins = .*|cors_allowed_origins = [\"*\"]|"
    edit "$config" "/^\[p2p\]/,/^\[/ s|^laddr = .*|laddr = \"tcp://0.0.0.0:26656\"|"
    edit "$config" "s|^persistent_peers = .*|persistent_peers = \"$peers\"|"
    edit "$config" "s|^addr_book_strict = .*|addr_book_strict = false|"
    edit "$config" "s|^allow_duplicate_ip = .*|allow_duplicate_ip = true|"
    edit "$app" "s|^minimum-gas-prices = .*|minimum-gas-prices = \"$MIN_GAS_PRICES\"|"
    edit "$app" "/^\[api\]/,/^\[/ s|^enable = .*|enable = true|"
    edit "$app" "/^\[api\]/,/^\[/ s|^address = .*|address = \"tcp://0.0.0.0:1317\"|"
    edit "$app" "/^\[api\]/,/^\[/ s|^enabled-unsafe-cors = .*|enabled-unsafe-cors = true|"
    edit "$app" "/^\[grpc\]/,/^\[/ s|^address = .*|address = \"0.0.0.0:9090\"|"
    expect "$config" '^laddr = "tcp://0.0.0.0:26657"'
    expect "$config" "^persistent_peers = \"$peers\""
    expect "$app" "^minimum-gas-prices = \"$MIN_GAS_PRICES\""
    expect "$app" '^address = "tcp://0.0.0.0:1317"'
    expect "$app" '^address = "0.0.0.0:9090"'
  done

  write_compose "$root/compose.yml"
  echo "localnet: $n validators of $CHAIN_ID in $OUT"
  echo "localnet: next: $0 up   (keys: $OUT/node*/validator-key.json, $OUT/user-key.json)"
}

write_compose() {
  local file=$1 i user
  user="$(id -u):$(id -g)"
  {
    echo "# Made by localnet.sh init for $CHAIN_ID: $VALIDATORS validators of $BINARY."
    echo "name: $(echo "$CHAIN_ID" | tr '[:upper:]' '[:lower:]' | tr -c 'a-z0-9_\n-' '-')"
    echo "services:"
    for ((i = 0; i < VALIDATORS; i++)); do
      cat <<YAML
  node$i:
    image: $IMAGE
    user: "$user"
    command: ["start", "--home", "/localnet/node$i"]
    restart: unless-stopped
    volumes:
      - ./node$i:/localnet/node$i
    ports:
      - "127.0.0.1:$((26657 + i)):26657"
      - "127.0.0.1:$((1317 + i)):1317"
      - "127.0.0.1:$((9090 + i)):9090"
    networks:
      localnet:
        ipv4_address: $(ip_of "$i")
YAML
    done
    cat <<YAML
networks:
  localnet:
    ipam:
      config:
        - subnet: $SUBNET.0/24
YAML
  } >"$file"
}

cmd_status() {
  local i height
  for ((i = 0; i < VALIDATORS; i++)); do
    height=$(curl -fsS "http://127.0.0.1:$((26657 + i))/status" 2>/dev/null \
      | sed -n 's/.*"latest_block_height":"\([0-9]*\)".*/\1/p')
    echo "node$i  rpc 127.0.0.1:$((26657 + i))  height ${height:-down}"
  done
}

cmd_clean() {
  [ -e "$OUT" ] || return 0
  [ -e "$OUT/$MARKER" ] || die "$OUT was not made by this script; remove it yourself"
  if [ -f "$OUT/compose.yml" ] && command -v docker >/dev/null; then
    compose down --remove-orphans || true
  fi
  rm -rf "$OUT"
}

case "${1:-}" in
  build) cmd_build ;;
  init) cmd_init ;;
  up) compose up -d ;;
  status) cmd_status ;;
  logs) compose logs -f ;;
  down) compose down ;;
  clean) cmd_clean ;;
  start) cmd_build && cmd_init && compose up -d ;;
  *) sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
