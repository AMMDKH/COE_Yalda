# syntax=reg.production.tpsl.ir/docker.io/docker/dockerfile:1

FROM reg.production.tpsl.ir/docker.io/nginx:1.30.6-alpine

RUN set -eux; \
    ALPINE_VER="$(cut -d. -f1,2 /etc/alpine-release)"; \
    printf '%s\n' \
    "https://reg.production.tpsl.ir/artifactory/alpine-remote/v${ALPINE_VER}/main" \
    "https://reg.production.tpsl.ir/artifactory/alpine-remote/v${ALPINE_VER}/community" \
    > /etc/apk/repositories; \
    apk update

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY . /usr/share/nginx/html

EXPOSE 80
