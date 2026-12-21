export function ThemeSwatch({ colors }) {
  return (
    <div className="theme-swatch" aria-hidden="true">
      {colors.map(color => <span key={color} style={{ backgroundColor: color }} />)}
    </div>
  )
}
