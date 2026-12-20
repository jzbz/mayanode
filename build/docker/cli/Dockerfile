FROM registry.gitlab.com/mayachain/devops/node-launcher:bitcoin-daemon-24.1 as bitcoin
FROM registry.gitlab.com/mayachain/devops/node-launcher:dash-daemon-23.1.3 as dash
FROM registry.gitlab.com/mayachain/devops/node-launcher:thornode-daemon-mocknet-1.126.0 as thorchain

FROM golang:1.22.3 AS build

RUN apt-get update && \
  apt-get install --no-install-recommends -y protobuf-compiler=3.12.4-1+deb11u1 jq=1.6-1 && \
  rm -rf /var/lib/apt/lists/*

# build geth since the image is alpine based
RUN go install github.com/ethereum/go-ethereum/cmd/geth@v1.11.5

# copy chain clis
COPY --from=bitcoin /usr/local/bin/bitcoin-cli /usr/local/bin/bitcoin-cli
COPY --from=dash /usr/local/bin/dash-cli /usr/local/bin/dash-cli
COPY --from=thorchain /usr/bin/thornode /usr/local/bin/thornode

# tss-lib-private is a private repo; skip proxy.golang.org/sumdb and resolve it
# via the git insteadOf below, redirecting to the mayachain mirror.
ENV GOPRIVATE=gitlab.com/thorchain/tss/tss-lib-private.git

WORKDIR /app
COPY go.mod go.sum ./
# Mount CI_JOB_TOKEN as a BuildKit secret to authenticate the private fetch.
# required=false keeps local `make` builds working when CI_JOB_TOKEN is unset.
RUN --mount=type=secret,id=ci_job_token,required=false \
    if [ -s /run/secrets/ci_job_token ]; then \
      git config --global url."https://gitlab-ci-token:$(cat /run/secrets/ci_job_token)@gitlab.com/mayachain/tss/tss-lib-private".insteadOf "https://gitlab.com/thorchain/tss/tss-lib-private"; \
    fi && \
    go mod download && \
    rm -f /root/.gitconfig

COPY . .

ARG TAG=mocknet
RUN make install
