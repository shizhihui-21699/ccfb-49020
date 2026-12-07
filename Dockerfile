# ---- build ----
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /chlorinecalc ./cmd/chlorinecalc

# ---- runtime ----
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Asia/Shanghai
WORKDIR /app
COPY --from=build /chlorinecalc /usr/local/bin/chlorinecalc
EXPOSE 8080
# 示例管网与结果可选挂载到 /app/examples；服务本身通过 /api/v1/example 内置示例。
ENTRYPOINT ["chlorinecalc"]
CMD ["serve", "-addr", ":8080"]
