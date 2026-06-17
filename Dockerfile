FROM golang:1.24-alpine AS build

WORKDIR /app
COPY go.mod ./
RUN go mod download
COPY . .
RUN go test ./... && go build -o /out/project-dashboard-server ./cmd/api

FROM alpine:3.21
WORKDIR /app
COPY --from=build /out/project-dashboard-server /app/project-dashboard-server
EXPOSE 8080
ENV ADDR=:8080
CMD ["/app/project-dashboard-server"]
