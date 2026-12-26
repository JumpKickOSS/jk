# Whether a finished run is to be run again: "rerun: ..." when every job that did not pass is one
# GitHub never gave a runner, else "no: ..." with the first reason. In: rerun.sh's list of the
# attempt's jobs, each {name, conclusion, runner_name, steps (their number), annotations (messages)}.
def lost:
  .conclusion == "cancelled" and .steps == 0 and (.runner_name // "") == ""
  and any(.annotations[]?; test("was not acquired by Runner of type hosted"));
[.[] | select(.conclusion != "success" and .conclusion != "skipped" and .conclusion != "neutral")] as $bad
| if length == 0 then "no: the run has no jobs"
  elif $bad == [] then "no: no job failed"
  else ([$bad[] | select(lost | not)][0]) as $real
  | if $real then "no: \($real.name) ended \($real.conclusion // "unfinished"), and not for want of a runner"
    else "rerun: no runner came for \([$bad[].name] | join(", "))" end
  end
