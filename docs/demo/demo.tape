# README demo GIF. Run from the repo root: RAMROOM_BIN=/tmp/ramroom vhs docs/demo/demo.tape
# Simulated free RAM (see setup.sh); the README says so under the GIF.
Output docs/demo.gif
Set Shell "bash"
Set FontSize 16
Set Width 1500
Set Height 520
Set Padding 24
Set TypingSpeed 40ms
Set Theme "Catppuccin Mocha"

Hide
Type "source docs/demo/setup.sh && clear" Enter
Sleep 25s
Show

Type "# another Claude session is running a backtest it said needs 7 GB" Enter
Sleep 500ms
Type "ramroom status | sed -n '4,5p'" Sleep 400ms Enter
Sleep 3s
Type "ramroom run --mem 6G -- python3 train.py" Sleep 600ms Enter
Sleep 16s
Hide
Type "kill %1" Enter
