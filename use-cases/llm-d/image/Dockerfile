# vLLM for CPU with the NixlConnector able to use the RDMA NICs of the lab.
#
# The image is Fedora, as the nodes are: its rdma-core has the userspace
# driver of the emulated RDMA NIC (ionic), matching the kernel of the nodes.
FROM quay.io/fedora/fedora:45

ARG VLLM_VERSION=0.35.0
# The NIXL version vLLM pins in requirements/kv_connectors.txt.
ARG NIXL_VERSION=1.5.2
# The UCX version NIXL says it was tested with.
ARG UCX_VERSION=1.23.0
ARG MODEL=facebook/opt-125m

# util-linux has lscpu, which vLLM binds its threads with.
RUN dnf -y -q install \
        rdma-core rdma-core-devel libibverbs-utils librdmacm-utils perftest \
        iproute pciutils jq git-core tar util-linux \
        gcc gcc-c++ make autoconf automake libtool cmake meson ninja-build \
        pkgconf-pkg-config patchelf numactl-devel \
        abseil-cpp-devel libaio-devel liburing-devel \
    && dnf -q clean all

# vLLM, CPU build. The x86 CPU wheel runs on AVX2 as well as on AVX512.
RUN curl -LsSf https://astral.sh/uv/install.sh | env UV_INSTALL_DIR=/usr/local/bin sh \
    && uv venv -q --python 3.12 --seed --managed-python /opt/vllm \
    && . /opt/vllm/bin/activate \
    && uv pip install -q --torch-backend cpu \
        "https://github.com/vllm-project/vllm/releases/download/v${VLLM_VERSION}/vllm-${VLLM_VERSION}+cpu-cp38-abi3-manylinux_2_39_x86_64.whl" \
    && uv cache clean -q

# UCX, built from source: NIXL needs a multi-threaded UCX, and the one of
# Fedora is not. It uses the rdma-core of the distribution.
RUN git clone -q --depth 1 -b "v${UCX_VERSION}" https://github.com/openucx/ucx.git /tmp/ucx \
    && cd /tmp/ucx \
    && ./autogen.sh > /dev/null \
    && ./configure --prefix=/opt/ucx --enable-shared --disable-static \
        --disable-doxygen-doc --enable-optimizations --enable-cma \
        --enable-devel-headers --with-verbs --with-rdmacm --enable-mt \
        --without-cuda --without-rocm --without-ze --without-java --without-go > /dev/null \
    && make -s -j"$(nproc)" > /dev/null \
    && make -s install > /dev/null \
    && echo /opt/ucx/lib > /etc/ld.so.conf.d/ucx.conf \
    && ldconfig \
    && rm -rf /tmp/ucx

# NIXL, built from source with only its UCX plugin: the wheels on PyPI bundle
# a UCX built for CUDA and a libibverbs with no ionic driver. It installs as
# nixl_cu12 whatever it is built for; the pure-Python "nixl" package of PyPI
# finds it under that name.
#   werror=false: the Abseil of Fedora deprecates calls NIXL makes.
#   force-fallback-for=asio: NIXL does not build with the asio of Fedora.
RUN . /opt/vllm/bin/activate \
    && uv pip install -q meson-python pybind11 pyyaml \
    && git clone -q --depth 1 -b "v${NIXL_VERSION}" https://github.com/ai-dynamo/nixl.git /tmp/nixl \
    && cd /tmp/nixl \
    && PKG_CONFIG_PATH=/opt/ucx/lib/pkgconfig pip wheel -q . --no-deps \
        --no-build-isolation --wheel-dir=/tmp/wheels \
        -Csetup-args=-Ducx_path=/opt/ucx \
        -Csetup-args=-Denable_plugins=UCX \
        -Csetup-args=-Ddisable_gds_backend=true \
        -Csetup-args=-Dbuild_tests=false \
        -Csetup-args=-Dbuild_examples=false \
        -Csetup-args=-Dwith_trace=false \
        -Csetup-args=-Dwerror=false \
        -Csetup-args=--force-fallback-for=asio \
    && uv pip install -q --no-deps /tmp/wheels/nixl_cu12-*.whl "nixl==${NIXL_VERSION}" \
    && python -c 'import nixl._api' \
    && cd / && rm -rf /tmp/nixl /tmp/wheels && uv cache clean -q

# The model is in the image: the Pods download nothing.
ENV HF_HOME=/opt/huggingface
RUN /opt/vllm/bin/hf download "${MODEL}" > /dev/null

ENV PATH=/opt/vllm/bin:$PATH \
    HF_HUB_OFFLINE=1 \
    LD_PRELOAD=/opt/vllm/lib/libiomp5.so \
    MODEL=${MODEL}

COPY serve.sh /usr/local/bin/serve.sh
ENTRYPOINT ["/usr/local/bin/serve.sh"]
