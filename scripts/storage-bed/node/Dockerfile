# The two kinds of node of the storage test bed. ../bed.sh builds them.

# A node that is a container: Docker in Docker.
FROM docker:dind AS container
RUN apk add --no-cache bash curl e2fsprogs iproute2 iputils jq losetup mount openssh
COPY link /usr/local/bin/
COPY container/ /usr/local/bin/
ENTRYPOINT ["node"]

# A node that is a virtual machine: a container that runs QEMU and nothing
# else. Killing it is pulling the machine's plug.
FROM alpine:3.25 AS vm
RUN case "$(uname -m)" in \
		aarch64) packages="qemu-system-aarch64 aavmf" arch=arm64 ;; \
		x86_64) packages="qemu-system-x86_64" arch=amd64 ;; \
	esac \
	&& apk add --no-cache bash cdrkit curl e2fsprogs iproute2 openssh-client qemu-img $packages \
	&& cd /var/lib && image="debian-13-genericcloud-$arch.qcow2" \
	&& curl -fsSLO "https://cloud.debian.org/images/cloud/trixie/latest/$image" \
	&& curl -fsSL https://cloud.debian.org/images/cloud/trixie/latest/SHA512SUMS \
		| grep " $image\$" | sha512sum -c \
	&& mv "$image" debian.qcow2
COPY link /usr/local/bin/
COPY vm/ /usr/local/bin/
ENTRYPOINT ["node"]
