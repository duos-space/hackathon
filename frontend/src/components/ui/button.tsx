import type { ComponentProps } from 'react'
import { cva, type VariantProps } from 'class-variance-authority'
import { Slot } from 'radix-ui'
import { cn } from '@/components/ui/utils'

const buttonVariants = cva(
  'inline-flex cursor-pointer items-center justify-center gap-2.5 rounded-full font-semibold transition-colors disabled:pointer-events-none disabled:opacity-60 aria-disabled:cursor-wait [&_svg]:shrink-0',
  {
    variants: {
      variant: {
        default: 'bg-primary text-primary-foreground hover:bg-amber-200 active:bg-amber-400',
        outline: 'border border-white/35 bg-white/5 text-white hover:bg-white/15',
        ghost: 'hover:bg-slate-100',
      },
      size: {
        default: 'min-h-14 px-8 py-3 text-lg',
        sm: 'min-h-11 px-4 text-sm sm:text-base',
        icon: 'size-11',
      },
    },
    defaultVariants: { variant: 'default', size: 'default' },
  },
)

type ButtonProps = ComponentProps<'button'> &
  VariantProps<typeof buttonVariants> & { asChild?: boolean }

export function Button({ className, variant, size, asChild = false, ...props }: ButtonProps) {
  const Component = asChild ? Slot.Root : 'button'
  return (
    <Component
      data-slot="button"
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    />
  )
}
