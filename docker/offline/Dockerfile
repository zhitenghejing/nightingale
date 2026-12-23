ARG BASE
FROM ${BASE}
WORKDIR /app
COPY . /app/
ENV N9E_TOPOLOGY_SANDBOX=offline-vm
ENV TZ=Asia/Shanghai HOME=/tmp
USER 1000:1000
CMD ["/app/n9e","--configs","/app/etc"]
