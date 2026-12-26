# syntax=docker/dockerfile:1
#
# tmula in a container. The built console is committed, so this needs no Node.
#
#   docker build -t tmula .
#   docker run --rm -p 127.0.0.1:8080:8080 tmula
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=docker
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/tmula ./server/cmd/tmula

FROM alpine:3.24
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 tmula
COPY --from=build /out/tmula /usr/local/bin/
USER tmula
EXPOSE 8080
ENTRYPOINT ["tmula"]
# Inside a container "localhost" is the container alone, so it listens on every address.
CMD ["serve", "--addr", "0.0.0.0:8080", "--no-browser"]
