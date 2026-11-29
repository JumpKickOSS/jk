# Prints the jk root jk.toml with [workspace] modules = the given list, and without [release] (its files are not here).
import sys, re
text = open(sys.argv[1]).read(); mods = sys.argv[2:]
new = "modules = [\n" + "".join(f'  "{m}",\n' for m in mods) + "]\n"
text, n = re.subn(r'(?ms)^modules = \[\n.*?^\]\n', new, text, count=1); assert n == 1
text, n = re.subn(r'(?ms)^# The installers refuse.*?^\[release\]\nfiles = \[\n.*?^\]\n\n', '', text, count=1); assert n == 1
sys.stdout.write(text)
