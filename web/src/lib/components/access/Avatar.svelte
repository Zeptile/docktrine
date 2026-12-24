<script lang="ts">
  interface Props {
    name: string;
    // Invited: dashed outline; suspended: struck through
    state?: "active" | "invited" | "suspended";
    size?: "sm" | "md" | "lg";
  }
  let { name, state = "active", size = "md" }: Props = $props();

  let initials = $derived.by(() => {
    const words = name.split(/[\s._-]+/).filter(Boolean);
    return ((words[0]?.[0] ?? "?") + (words[1]?.[0] ?? "")).toUpperCase();
  });
  const sizes = { sm: "w-7 h-7 text-[11px]", md: "w-9 h-9 text-[12px]", lg: "w-14 h-14 text-base" };
</script>

<span
  class="relative shrink-0 rounded-full grid place-items-center font-semibold {sizes[size]}
    {state === 'invited'
    ? 'border-2 border-dashed border-input text-muted-foreground bg-card'
    : state === 'suspended'
      ? 'bg-muted text-muted-foreground line-through decoration-destructive decoration-2'
      : 'bg-foreground text-background'}"
  aria-hidden="true">{initials}</span
>
