FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN go mod tidy && CGO_ENABLED=0 go build -o /out/api .

FROM alpine:3.20
COPY --from=build /out/api /usr/local/bin/api
EXPOSE 8080
CMD ["api"]
