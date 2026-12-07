interface AvatarProps {
  initials: string;
  color: string;
  size?: "small" | "medium" | "large";
  online?: boolean;
}

const sizeClasses = {
  small: "size-9 text-xs",
  medium: "size-11 text-sm",
  large: "size-12 text-sm",
};

export function Avatar({
  initials,
  color,
  size = "medium",
  online = false,
}: AvatarProps) {
  return (
    <span
      aria-hidden="true"
      className={`relative inline-grid shrink-0 place-items-center rounded-full font-semibold text-slate-700 ${sizeClasses[size]}`}
      style={{ backgroundColor: color }}
    >
      {initials}
      {online && (
        <span className="absolute right-0 bottom-0 size-3 rounded-full border-2 border-white bg-emerald-500" />
      )}
    </span>
  );
}
