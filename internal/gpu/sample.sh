# Prints one line per GPU about four times a second. Runs on the machine with
# the GPU, locally or fed to "sh -s" over SSH.
#
# NVIDIA: nvidia-smi's CSV. AMD on Linux: raw values from sysfs, marked "amd".
# Apple silicon: macmon's JSON.
if [ "$(uname -s)" = Darwin ]; then
	# A shell started by SSH does not have Homebrew in its PATH.
	for m in "$(command -v macmon)" /opt/homebrew/bin/macmon /usr/local/bin/macmon; do
		[ -n "$m" ] && [ -x "$m" ] && exec "$m" pipe -i 250 --soc-info
	done
	echo "on macOS the GPU is read with macmon, which is not installed (brew install macmon)" >&2
	exit 3
fi

if command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -L >/dev/null 2>&1; then
	q=index,name,power.draw,temperature.gpu,clocks.sm,clocks.mem,utilization.gpu,memory.used,memory.total
	# Older drivers do not know the throttle reasons.
	r=clocks_event_reasons.sw_thermal_slowdown,clocks_event_reasons.hw_thermal_slowdown
	nvidia-smi --query-gpu="$q,$r" --format=csv,noheader,nounits >/dev/null 2>&1 && q="$q,$r"
	exec nvidia-smi --query-gpu="$q" --format=csv,noheader,nounits -lms 250
fi

# A sleeping card answers "busy": the value is then left empty.
get() {
	v=
	[ -r "$1" ] && { read -r v <"$1"; } 2>/dev/null
}

cards=
for d in /sys/class/drm/card[0-9]*/device; do
	[ -r "$d/mem_info_vram_total" ] && cards="$cards $d"
done
if [ -z "$cards" ]; then
	echo "no NVIDIA or AMD GPU found" >&2
	exit 3
fi
for d in $cards; do
	i=${d%/device}
	i=${i##*card}
	n=$(lspci -s "$(basename "$(readlink -f "$d")")" 2>/dev/null | sed -e 's/^[^ ]* [^:]*: //' -e 's/,//g' -e 's/.*\[\([^]]*\)\][^[]*$/\1/')
	eval "name_$i=\${n:-AMD GPU}"
done

while :; do
	for d in $cards; do
		i=${d%/device}
		i=${i##*card}
		power= temp= sclk= mclk=
		for h in "$d"/hwmon/hwmon*; do
			get "$h/power1_average"
			[ -n "$v" ] || get "$h/power1_input"
			power=$v
			get "$h/temp1_input"; temp=$v
			get "$h/freq1_input"; sclk=$v
			get "$h/freq2_input"; mclk=$v
		done
		get "$d/gpu_busy_percent"; busy=$v
		get "$d/mem_info_vram_used"; used=$v
		get "$d/mem_info_vram_total"; total=$v
		eval "n=\$name_$i"
		echo "amd,$i,$n,$power,$temp,$sclk,$mclk,$busy,$used,$total" || exit 0
	done
	sleep 0.25
done
