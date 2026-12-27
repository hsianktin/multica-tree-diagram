# Multica gang helper (DEMO1-1186), written by the daemon for a gang master.
#
#     using Distributed
#     include(ENV["MULTICA_GANG_JL"])
#     MulticaGang.addprocs()          # connects every worker of the gang
#
# The workers are started and supervised by the compute daemon on each host;
# this helper waits for their endpoint files and connects to them.
module MulticaGang

using Distributed

export gang_endpoints

struct GangManager <: ClusterManager
    endpoints::Vector{Tuple{String,Int}}
end

function Distributed.launch(m::GangManager, ::Dict, launched::Array, c::Condition)
    for (host, port) in m.endpoints
        wc = WorkerConfig()
        wc.host = host
        wc.port = port
        push!(launched, wc)
    end
    notify(c)
end

Distributed.manage(::GangManager, ::Integer, ::WorkerConfig, ::Symbol) = nothing

"""
    members() -> Vector{NamedTuple}

The gang's worker groups: job id, worker count and host.
"""
function members()
    out = NamedTuple{(:job, :workers, :host),Tuple{String,Int,String}}[]
    for item in split(get(ENV, "MULTICA_GANG_MEMBERS", ""), ','; keepempty=false)
        job, rest = split(item, '='; limit=2)
        n, host = split(rest, '@'; limit=2)
        push!(out, (job=String(job), workers=parse(Int, n), host=String(host)))
    end
    out
end

"""
    gang_endpoints(; timeout=600) -> Vector{Tuple{String,Int}}

Wait until every worker group has published its endpoints and return them.
"""
function gang_endpoints(; timeout::Real=600)
    dir = ENV["MULTICA_GANG_DIR"]
    groups = members()
    isempty(groups) && error("MULTICA_GANG_MEMBERS is empty: this job is not a gang master")
    deadline = time() + timeout
    eps = Tuple{String,Int}[]
    for g in groups
        path = joinpath(dir, g.job * ".endpoints")
        while true
            # Listing the directory revalidates NFS attribute caches.
            if isfile(path) || (isdir(dir) && basename(path) in readdir(dir))
                lines = filter(!isempty, strip.(readlines(path)))
                if length(lines) >= g.workers
                    for line in lines
                        host, port = split(line)
                        push!(eps, (String(host), parse(Int, port)))
                    end
                    break
                end
            end
            time() > deadline && error("worker group $(g.job) on $(g.host) did not publish endpoints within $(timeout)s")
            sleep(0.5)
        end
    end
    eps
end

"""
    addprocs(; timeout=600, kwargs...) -> Vector{Int}

Connect every worker of the gang and return their ids. `kwargs` go to
`Distributed.addprocs` (e.g. `topology`).
"""
function addprocs(; timeout::Real=600, kwargs...)
    Distributed.cluster_cookie(ENV["MULTICA_GANG_COOKIE"])
    Distributed.addprocs(GangManager(gang_endpoints(; timeout)); kwargs...)
end

end # module
