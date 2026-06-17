FROM golang:1.26-alpine AS builder
WORKDIR /app
# 三个 module 的 go.mod/go.sum(root 通过 replace 引用本地 gsf、rorm 子 module)
COPY go.mod go.sum ./
COPY gsf/go.mod gsf/go.sum ./gsf/
COPY rorm/go.mod rorm/go.sum ./rorm/
RUN go mod download
COPY . .
RUN go build -o /server ./examples/gameserver/

FROM alpine:latest
RUN apk add --no-cache ca-certificates
COPY --from=builder /server /server
ENTRYPOINT ["/server"]
