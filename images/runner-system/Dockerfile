# The image of the runner system. It holds the command of the person and
# everything that the command puts into the outer machine. images/build.sh makes
# the folder that it is built from.
FROM docker:29.10.2-cli@sha256:cc8dfc3346c62e18fef4a763004e6a4a09edbe23c2796b5a531bc416fea27439

COPY programs /usr/local/lib/runner-system
COPY basic-environment.tar /usr/local/share/basic-environment.tar

ENTRYPOINT ["/usr/local/lib/runner-system/runner-system"]
