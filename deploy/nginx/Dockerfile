FROM node:24-alpine AS public-build

ARG ZTAPI_SOURCE_COMMIT

RUN corepack enable
WORKDIR /workspace

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY web/console/package.json web/console/package.json
RUN pnpm install --frozen-lockfile --filter @ztapi/console...

COPY web/console web/console
RUN test "${#ZTAPI_SOURCE_COMMIT}" -eq 40 \
    && VITE_ZTAPI_SOURCE_URL="https://github.com/Mandked4bz/ztapi-source/tree/${ZTAPI_SOURCE_COMMIT}" \
       pnpm --filter @ztapi/console build

FROM oven/bun:1.3.14-alpine AS admin-build

WORKDIR /workspace/server/web

COPY server/web/package.json server/web/bun.lock ./
COPY server/web/classic/package.json classic/package.json
COPY server/web/default/package.json default/package.json
RUN bun install --frozen-lockfile --filter react-template

COPY server/web/classic classic
COPY web/console/public/brand/ztapi-favicon.png /workspace/web/console/public/brand/ztapi-favicon.png
WORKDIR /workspace/server/web/classic
ARG VITE_REACT_APP_VERSION
ARG ZTAPI_SOURCE_COMMIT
RUN VITE_ZTAPI_ADMIN_APP=true \
    VITE_REACT_APP_VERSION="${VITE_REACT_APP_VERSION:-ztapi}" \
    VITE_ZTAPI_SOURCE_URL="https://github.com/Mandked4bz/ztapi-source/tree/${ZTAPI_SOURCE_COMMIT}" \
    bun run build \
    && grep -Fq 'ZTAPI 管理后台' dist/index.html

FROM nginx:1.29-alpine
ARG ZTAPI_RELEASE_VERSION
ARG ZTAPI_SOURCE_COMMIT
COPY --from=public-build /workspace/web/console/dist/ /usr/share/nginx/public/
COPY --from=admin-build /workspace/server/web/classic/dist/ /usr/share/nginx/admin/
COPY deploy/nginx/ztapi.conf /etc/nginx/conf.d/default.conf
COPY server/LICENSE server/NOTICE server/THIRD-PARTY-LICENSES.md /licenses/
RUN test "${#ZTAPI_RELEASE_VERSION}" -eq 40 \
    && test "${#ZTAPI_SOURCE_COMMIT}" -eq 40 \
    && case "$ZTAPI_RELEASE_VERSION" in *[!0-9a-f]*) exit 1 ;; esac \
    && sed -i "s|__ZTAPI_RELEASE_COMMIT__|${ZTAPI_RELEASE_VERSION}|g" /etc/nginx/conf.d/default.conf \
    && sed -i "s|__ZTAPI_SOURCE_COMMIT__|${ZTAPI_SOURCE_COMMIT}|g" /etc/nginx/conf.d/default.conf \
    && ! grep -Eq '__ZTAPI_(RELEASE|SOURCE)_COMMIT__' /etc/nginx/conf.d/default.conf \
    && sed -i '/worker_processes  auto;/a worker_rlimit_nofile  65535;' /etc/nginx/nginx.conf \
    && sed -i 's/worker_connections  1024;/worker_connections  8192;/' /etc/nginx/nginx.conf \
    && grep -Fq 'worker_rlimit_nofile  65535;' /etc/nginx/nginx.conf \
    && grep -Fq 'worker_connections  8192;' /etc/nginx/nginx.conf
