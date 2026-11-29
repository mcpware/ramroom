# Stand-in for another session's heavy job in the README demo (docs/demo/demo.tape):
# holds about 2.5 GB for the given number of seconds.
import sys, time
data = bytearray(2500 * 1024 * 1024)
time.sleep(float(sys.argv[1]) if len(sys.argv) > 1 else 20)
