# Launches one gang worker group (DEMO1-1186). Run by the daemon as
#   bash -c <this> multica-gang-worker <count> <julia> [exeflags...]
# with MULTICA_GANG_{DIR,COOKIE,BIND,LABEL} in the environment. Every worker
# is a child of this shell, so the daemon profiles and cancels them as the
# job's process tree.
set -u
count=$1
julia=$2
shift 2
dir=$MULTICA_GANG_DIR
label=$MULTICA_GANG_LABEL
bind=$MULTICA_GANG_BIND
startup=${MULTICA_GANG_STARTUP_SECONDS:-600}
mkdir -p "$dir" || exit 1

pids=()
logs=()
for ((i = 1; i <= count; i++)); do
	log="$dir/$label-$i.log"
	logs+=("$log")
	"$julia" "$@" --worker="$MULTICA_GANG_COOKIE" --bind-to "$bind" >"$log" 2>&1 </dev/null &
	pids+=($!)
done
echo "started $count workers: ${pids[*]}"

stop_all() {
	kill "${pids[@]}" 2>/dev/null
	wait
}
trap 'stop_all; exit 143' TERM INT

# Each worker prints julia_worker:<port>#<address> once it listens.
endpoints=()
deadline=$((SECONDS + startup))
for ((i = 0; i < count; i++)); do
	while :; do
		line=$(grep -m1 -o 'julia_worker:[0-9]*#' "${logs[$i]}" 2>/dev/null)
		if [ -n "$line" ]; then
			port=${line#julia_worker:}
			endpoints+=("$bind ${port%#}")
			break
		fi
		if ! kill -0 "${pids[$i]}" 2>/dev/null; then
			echo "worker $((i + 1)) exited before listening; log ${logs[$i]}:" >&2
			tail -n 20 "${logs[$i]}" >&2
			stop_all
			exit 1
		fi
		if ((SECONDS > deadline)); then
			echo "worker $((i + 1)) did not listen within ${startup}s" >&2
			stop_all
			exit 1
		fi
		sleep 0.2
	done
done
tmp="$dir/.$label.endpoints.tmp"
printf '%s\n' "${endpoints[@]}" >"$tmp" && mv -f "$tmp" "$dir/$label.endpoints" || {
	stop_all
	exit 1
}
echo "listening: ${endpoints[*]}"

# Workers exit 0 when the master removes them or ends normally, and 1 when
# the master's connection is lost.
status=0
for ((i = 0; i < count; i++)); do
	wait "${pids[$i]}"
	code=$?
	echo "worker $((i + 1)) (pid ${pids[$i]}) exited $code"
	if [ "$code" -ne 0 ]; then
		status=$code
	fi
done
exit $status
