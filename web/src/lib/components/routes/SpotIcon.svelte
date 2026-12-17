<script lang="ts">
  // A backend's state as an icon, so colour isn't the only sign
  import { CircleCheck, CircleX, CircleHelp, CircleMinus, CircleDashed, CirclePause, LifeBuoy, Hourglass, Moon, Unplug, Loader } from "lucide-svelte";
  import type { Icon, Level } from "./diagram";
  import { levelClass } from "./util";
  let { icon, level }: { icon: Icon; level: Level } = $props();
  const icons = { ok: CircleCheck, failing: CircleX, draining: Hourglass, lost: Unplug, asleep: Moon, standby: CirclePause, backup: LifeBuoy, waiting: Loader, unchecked: CircleDashed, unknown: CircleHelp, off: CircleMinus };
  let I = $derived(icons[icon]);
</script>

<I class="size-4 shrink-0 {levelClass[level]}" aria-hidden="true" />
