FROM docker:29-cli@sha256:eade43d42d61395f3378ab33afb671f8f31cdc1429a525341911346348173c35 AS docker-cli

# Bookworm's full Node image includes Git and the shell used by build plans.
FROM node:26.15.0-bookworm@sha256:b355f0cc26c413eda7a4e04be3d14a992b5aa37ee2a5d772f626f01f77c47255
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --chmod=0555 node /node
ARG NODE_TYPE
ENV MEMQL_NODE_TYPE=${NODE_TYPE}
USER 10001:10001
ENTRYPOINT ["/node"]
