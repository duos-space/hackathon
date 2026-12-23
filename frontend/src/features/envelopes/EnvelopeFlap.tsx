import { Snowflake, Sparkles, TreePine } from 'lucide-react'

export function EnvelopeFlap({ number }: { number: number }) {
  const Stamp = [Snowflake, TreePine, Sparkles][number - 1] ?? Snowflake
  return (
    <div className="envelope-flap" aria-hidden="true">
      <span className="envelope-number">№ 0{number}</span>
      <span className="envelope-stamp"><Stamp size={26} strokeWidth={1.7} /></span>
    </div>
  )
}
