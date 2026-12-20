#
# MAYAChain
#

#
# Build
FROM registry.gitlab.com/mayachain/mayanode:builder-v9@sha256:7ce6f582a545c1606899543fa66c15424c093b0a1f314fe4def0684cda2fef32 AS build

# Static library linking - libraries compiled into binary
ENV CGO_ENABLED=1
ENV CGO_LDFLAGS="-static-libgcc -static-libstdc++ -Wl,--allow-multiple-definition /usr/lib/libzec.a /usr/lib/libradix_engine_toolkit_uniffi.a -lm -ldl -lpthread"
ENV ZEC_LIB=/usr/lib/libzec.a

WORKDIR /app

# Copy static libraries for build
COPY ./lib/libradix_engine_toolkit_uniffi.a /usr/lib/
COPY ./lib/libzec.a /usr/lib/

# tss-lib-private is a private repo; skip proxy.golang.org/sumdb and resolve it
# via the git insteadOf below, redirecting to the mayachain mirror.
ENV GOPRIVATE=gitlab.com/thorchain/tss/tss-lib-private.git

COPY go.mod go.sum ./
COPY chain/xrd/radix-engine-toolkit-go ./chain/xrd/radix-engine-toolkit-go
# Mount CI_JOB_TOKEN as a BuildKit secret to authenticate the private fetch.
# required=false keeps local `make` builds working when CI_JOB_TOKEN is unset.
RUN --mount=type=secret,id=ci_job_token,required=false \
    if [ -s /run/secrets/ci_job_token ]; then \
      git config --global url."https://gitlab-ci-token:$(cat /run/secrets/ci_job_token)@gitlab.com/mayachain/tss/tss-lib-private".insteadOf "https://gitlab.com/thorchain/tss/tss-lib-private"; \
    fi && \
    go mod download && \
    rm -f /root/.gitconfig

COPY . .

ARG TAG=mainnet
ARG NET=mainnet

# Standard build with the system's gcc (glibc)
RUN TAG=${TAG} make install

FROM registry.gitlab.com/mayachain/mayanode:runner-base-v5@sha256:e0e470b2f361b8363128f76a267604a374e0ba4e0ec027519896e594f59884e4

COPY build/scripts /scripts

# Copy the compiled binaries over (libraries are statically linked, no runtime copies needed)
COPY --from=build /go/bin/generate /go/bin/recover-keyshare-backup /go/bin/mayanode /go/bin/bifrost /usr/bin/

# Zcash Sapling params are bundled into libzec.a (zcash_proofs bundled-prover);
# no runtime download or filesystem provisioning is needed.

# Ensure binaries are executable
RUN chmod +x /usr/bin/generate /usr/bin/recover-keyshare-backup /usr/bin/mayanode /usr/bin/bifrost

# default to mainnet
ARG TAG=mainnet
ENV NET=$TAG

# default to fullnode
CMD ["/scripts/fullnode.sh"]
