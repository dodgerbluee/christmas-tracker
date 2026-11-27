FROM node:22-bookworm-slim AS frontend
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/angular.json web/tsconfig.json ./
COPY web/src ./src
RUN npm run build

FROM golang:1.26-alpine AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go schema.sql ./
ENV CGO_ENABLED=0
RUN go test -trimpath ./... && go build -trimpath -o /out/christmas .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=backend /out/christmas /usr/local/bin/christmas
COPY --from=frontend /src/web/dist/gift-tracker/browser /app/web
ENV ADDR=0.0.0.0:8080 \
    DATA_DIR=/data \
    WEB_DIR=/app/web
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/christmas"]
