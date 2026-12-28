FROM gcr.io/oss-fuzz-base/base-builder-go@sha256:93a3b5744ecba47ca6eea0019b05f6b4f6d7d90ced07112d01c5ebe63a310eb3
RUN go install github.com/AdamKorcz/go-118-fuzz-build@2b5cbb29f3e2e08ef2032ac4dc88a40a3a1e9e5f
# What was checked out, for a pull request to be fuzzed and not the main branch
COPY . $SRC/go-dbsp
COPY .clusterfuzzlite/build.sh $SRC/
WORKDIR $SRC/go-dbsp
