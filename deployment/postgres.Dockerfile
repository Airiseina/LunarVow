FROM postgres:17.11-bookworm AS build
ARG DEBIAN_MIRROR=http://mirrors.aliyun.com
ARG PGDG_MIRROR=http://mirrors.aliyun.com/postgresql/repos/apt
RUN if [ -n "$DEBIAN_MIRROR" ]; then sed -i "s|http://deb.debian.org|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
    && if [ -n "$PGDG_MIRROR" ]; then sed -i "s|http://apt.postgresql.org/pub/repos/apt|$PGDG_MIRROR|g" /etc/apt/sources.list.d/pgdg.list; fi \
    && PG_PKG_VER="$(dpkg-query -W -f='${Version}' postgresql-17)" \
    && apt-get update && apt-get install -y --no-install-recommends \
    build-essential cmake git ca-certificates "postgresql-server-dev-17=${PG_PKG_VER}" && rm -rf /var/lib/apt/lists/*
WORKDIR /build
ENV PG_CONFIG=/usr/lib/postgresql/17/bin/pg_config
RUN git clone --depth 1 --branch v0.8.1 https://github.com/pgvector/pgvector.git vector \
    && make -C vector -j2 OPTFLAGS="" && make -C vector DESTDIR=/stage install
RUN git clone --depth 1 --branch v1.6.0 https://github.com/timescale/pg_textsearch.git textsearch \
    && make -C textsearch -j2 && make -C textsearch DESTDIR=/stage install
RUN git init jieba && git -C jieba remote add origin https://github.com/jaiminpan/pg_jieba.git \
    && git -C jieba fetch --depth 1 origin d0ffac8028328b2566a889ff4db3d74ba63d1b42 \
    && git -C jieba checkout --detach FETCH_HEAD && git -C jieba submodule update --init --recursive \
    && cmake -S jieba -B jieba/build -DPostgreSQL_TYPE_INCLUDE_DIR=/usr/include/postgresql/17/server \
         -DPostgreSQL_PG_CONFIG=/usr/lib/postgresql/17/bin/pg_config \
    && cmake --build jieba/build -j2 && DESTDIR=/stage cmake --install jieba/build

FROM postgres:17.11-bookworm
COPY --from=build /stage/ /
