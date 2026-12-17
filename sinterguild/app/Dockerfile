# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:8a32c8cf649a49915a66e81e7a609223c708d0adabf288ee3f4077d765542f85 AS build
WORKDIR /src/sinterguild/app
COPY sinterguild/app/package.json sinterguild/app/package-lock.json ./
COPY sinterguild/app/.npmrc ./
COPY sinterguild/ui/package.json /src/sinterguild/ui/
COPY sinterguild/ui/src/ /src/sinterguild/ui/src/
RUN npm ci --ignore-scripts
COPY sinterguild/app/ ./
COPY sinterguild/connection/package.json /src/sinterguild/connection/
COPY sinterguild/connection/src/ /src/sinterguild/connection/src/
COPY forge-chat/frontend/package.json /src/forge-chat/frontend/
COPY forge-chat/frontend/src/ /src/forge-chat/frontend/src/
RUN NEXT_TELEMETRY_DISABLED=1 npm run build

FROM node:24-alpine@sha256:8a32c8cf649a49915a66e81e7a609223c708d0adabf288ee3f4077d765542f85
WORKDIR /app
COPY --chown=node:node sinterguild/app/server.mjs sinterguild/app/auth-gateway.mjs sinterguild/app/product.mjs sinterguild/app/worker-ingress.mjs sinterguild/app/machine-setup.mjs sinterguild/app/machine-compose.yaml ./
COPY --from=build --chown=node:node /src/sinterguild/app/out/ ./out/
ENV SINTERGUILD_HOST=0.0.0.0 SINTERGUILD_PORT=8080
USER node
EXPOSE 8080
CMD ["node", "server.mjs"]
