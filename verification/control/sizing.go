package main

// The wrapper's only loop ranges over a finite nonempty Split result.
// At every part Atoi either fails or returns a machine int. The two
// guards establish the bounds in partStep. The fresh map starts empty,
// and successful insertRange calls preserve the invariant for the next
// part. Therefore a successful count is always in 1..32.
//
// On the positive-limit domain, Resources and Memory.Limit exist.
// Nil CPU fields default to one CPU and zero quota. The validated
// quota and optional count then meet reservedCall in memory.gobra.
func sizing() {
	const size = "internal/bundle/size.go"
	const memory = "internal/bundle/memory.go"
	check([]string{size, memory}, []string{`package bundle
    import (
        "fmt"
        "os"
        "runtime"
        "strconv"
        "strings"
        specs "github.com/opencontainers/runtime-spec/specs-go"
    )
    func SizeOf(spec *specs.Spec, systemCPUs, systemMemMiB int) (Size,error){
        s:=Size{MemMiB:guestMemMiB(0,DefaultVCPUs,systemMemMiB),VCPUs:DefaultVCPUs}
        if spec==nil || spec.Linux==nil || spec.Linux.Resources==nil {return s,nil}
        r:=spec.Linux.Resources
        if err:=s.readCPUs(r,systemCPUs);err!=nil{return Size{},err}
        limit:=memoryLimit(r)
        s=finishSizing(s,limit,systemMemMiB)
        if s.MemMiB==0{return Size{},fmt.Errorf("memory limit %d bytes is too large (at most %d MiB)",limit,maxLimitMiB)}
        return s,nil
    }
    func memoryLimit(r *specs.LinuxResources) int64 {
        if r.Memory==nil || r.Memory.Limit==nil {return 0}
        return *r.Memory.Limit
    }
    func (s *Size) readCPUs(r *specs.LinuxResources,systemCPUs int) error{
        if r.CPU==nil{return nil}
        if r.CPU.Quota!=nil && *r.CPU.Quota>0{
            q,p:=uint64(*r.CPU.Quota),cpuPeriod(r)
            if p<minCPUPeriod || p>maxCPUPeriod || q<minCPUQuota{
                return fmt.Errorf("a CPU quota of %d in each %d µs is outside what the kernel takes (a period of %d to %d µs, a quota of at least %d)",q,p,minCPUPeriod,maxCPUPeriod,minCPUQuota)
            }
            s.VCPUs,s.CPUQuota,s.CPUPeriod=quotaSize(q,p,systemCPUs),q,p
        }
        if r.CPU.Cpus!=""{
            n,err:=countCPUs(r.CPU.Cpus)
            if err!=nil{return err}
            s.VCPUs=n
        }
        return nil
    }
    func cpuPeriod(r *specs.LinuxResources) uint64 {
        if r.CPU.Period!=nil && *r.CPU.Period>0{return *r.CPU.Period}
        return 100000
    }
    func countCPUs(list string)(int,error){
        bad:=func()(int,error){return 0,fmt.Errorf("CPU set %q is not a list such as 0-2,4",list)}
        seen:=map[int]bool{}
        for _,part:=range strings.Split(list,","){
            lo,hi,isRange:=strings.Cut(strings.TrimSpace(part),"-")
            a,err:=strconv.Atoi(lo)
            if err!=nil || a<0{return bad()}
            b:=a
            if isRange{if b,err=strconv.Atoi(hi);err!=nil || b<a{return bad()}}
            if !insertRange(seen,a,b){
                return 0,fmt.Errorf("CPU set %q names more than %d CPUs; a microVM has at most %d",list,MaxVCPUs,MaxVCPUs)
            }
        }
        return len(seen),nil
    }
    `, `package bundle
    const (minCPUPeriod,maxCPUPeriod,minCPUQuota=1000,1000000,1000)
    `}, []mutation{
		{size, "return *r.Memory.Limit", "return 0"},
		{size, "return len(seen), nil", "return len(seen)+1, nil"},
		{size, "b < a", "b < 0"},
		{size, "s.VCPUs = n", "s.VCPUs = 0"},
		{size, "s = finishSizing(s, limit, systemMemMiB)", "s = finishSizing(s, 0, systemMemMiB)"},
		{size, "p > maxCPUPeriod", "p == maxCPUPeriod"},
		{memory, "1000, 1000000, 1000", "1000, 2000000, 1000"},
	})
}
