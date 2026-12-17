# The development node image: an Ubuntu node with the SSH server the kboot
# join commands prepare ready to start, so the node-ubuntu target only starts
# the container and wires the SSH credentials instead of installing packages
# at runtime. The base image is the NODE_IMAGE pin in make/dev.mk, passed as
# the NODE_IMAGE build argument.
ARG NODE_IMAGE
FROM ${NODE_IMAGE}

RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y openssh-server iproute2 \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -m 700 /run/sshd /root/.ssh \
    && chmod 700 /root \
    && ssh-keygen -q -t ed25519 -f /etc/ssh/host_ed25519 -N ""

CMD ["/usr/sbin/sshd", "-D", "-e", "-h", "/etc/ssh/host_ed25519"]