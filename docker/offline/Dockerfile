ARG BASE
FROM ${BASE}
WORKDIR /app
COPY . /app/
ENV TZ=Asia/Shanghai HOME=/tmp
USER 1000:1000
CMD ["/app/n9e","--configs","/app/etc"]
