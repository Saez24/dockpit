Pull stream fixtures - PRELIMINARY.

Built from the Docker Engine API v1.44 definitions (CreateImageInfo,
ProgressDetail, ErrorDetail) and moby's jsonmessage line format, not from a
recording. They must be replaced or confirmed by VM recordings (overlay2 and
containerd image store) per image-pull spec §14. RAW-REGISTRY-TEXT in
pull_error.jsonl is replaced by each test case.
