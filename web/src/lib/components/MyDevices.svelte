<script lang="ts">
  import Devices from "./devices/Devices.svelte";
</script>

<div class="mb-6">
  <h1 class="engraved text-[2rem] leading-none">My devices</h1>
  <p class="text-muted-foreground mt-2 max-w-2xl">
    Your laptop or phone on Docktrine's private network, with the standard WireGuard app. A device reaches the private services you may connect to, and
    nothing else: only their addresses go through the tunnel.
  </p>
</div>

<Devices />
