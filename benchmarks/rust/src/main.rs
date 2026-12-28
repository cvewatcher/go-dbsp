// Maintains the result of a program with one of the engines in Rust, over a stream
// of changes. The programs and the output are those of the command engine, in Go.
use dbsp::{
    typed_batch::{IndexedZSetReader, OrdZSet, SpineSnapshot},
    utils::{Tup2, Tup3},
    OutputHandle, RootCircuit, Runtime, Stream, ZSetHandle,
};
use differential_dataflow::input::InputSession;
use std::{
    cell::RefCell,
    collections::HashMap,
    fs::{read_to_string, File},
    io::{BufRead, BufReader},
    rc::Rc,
    sync::atomic::Ordering::Relaxed,
};

struct Change {
    relation: String,
    a: u32,
    b: u32,
    weight: i64,
}

struct Step {
    event: String,
    changes: Vec<Change>,
}

mod meter;
mod platform;

use meter::{Cost, Meter};

type Record = (u32, u32, u32);

fn main() {
    let args: Vec<String> = std::env::args().collect();
    let before = meter::held();
    let steps = read(&args[3]);
    match (args[1].as_str(), args[2].as_str()) {
        ("dbsp-rust", "platform") => platform::dbsp_crate(steps),
        ("differential", "platform") => platform::differential(steps),
        ("dbsp-rust", program) => dbsp_crate(steps, program == "attack"),
        ("differential", program) => differential(steps, program == "attack"),
        other => panic!("no engine {other:?}"),
    }
    let held = meter::HELD.load(Relaxed) - before;
    println!("held {}", held / 1024);
    let status = read_to_string("/proc/self/status").unwrap();
    let peak = status.lines().find(|l| l.starts_with("VmHWM:")).unwrap();
    println!("peak {}", peak.split_whitespace().nth(1).unwrap());
}

fn read(path: &str) -> Vec<Step> {
    let mut steps: Vec<Step> = vec![];
    for line in BufReader::new(File::open(path).unwrap()).lines() {
        let line = line.unwrap();
        let f: Vec<&str> = line.split(' ').collect();
        if f[0].parse::<usize>().unwrap() == steps.len() {
            steps.push(Step {
                event: f[1].to_string(),
                changes: vec![],
            })
        }
        steps.last_mut().unwrap().changes.push(Change {
            relation: f[2].to_string(),
            a: f[3].parse().unwrap(),
            b: f[4].parse().unwrap(),
            weight: f[5].parse().unwrap(),
        });
    }
    steps
}

// The finalizer of SplitMix64, for a digest that ignores the order.
fn mix((a, b, c): Record) -> u64 {
    let mut z = ((a as u64) << 32) | b as u64;
    z ^= (c as u64).wrapping_mul(0xD6E8FEB86659FD93);
    z = z.wrapping_add(0x9E3779B97F4A7C15);
    z = (z ^ (z >> 30)).wrapping_mul(0xBF58476D1CE4E5B9);
    z = (z ^ (z >> 27)).wrapping_mul(0x94D049BB133111EB);
    z ^ (z >> 31)
}

fn print(event: &str, records: impl Iterator<Item = (Record, i64)>, cost: Cost) {
    let (mut size, mut digest) = (0u64, 0u64);
    for (r, w) in records {
        if w != 0 {
            size += 1;
            digest = digest.wrapping_add(mix(r).wrapping_mul(w as u64));
        }
    }
    println!(
        "{event} {size} {digest:016x} {:.1} {} {}",
        cost.elapsed.as_nanos() as f64 / 1000.,
        cost.bytes,
        cost.allocations
    );
}

type Pairs = Stream<RootCircuit, OrdZSet<Tup2<u32, u32>>>;
type Ones = Stream<RootCircuit, OrdZSet<u32>>;
type Records = Stream<RootCircuit, OrdZSet<Tup3<u32, u32, u32>>>;

fn dbsp_closure(links: &Pairs) -> Records {
    let paths = links
        .circuit()
        .recursive(|child, path: Stream<_, OrdZSet<Tup2<u32, u32>>>| {
            let links = links.delta0(child);
            let by_end = path.map_index(|&Tup2(x, y)| (y, x));
            let by_start = links.map_index(|Tup2(x, y)| (*x, *y));
            Ok(links.plus(&by_end.join(&by_start, |_, x, z| Tup2(*x, *z))))
        })
        .unwrap();
    paths.map(|Tup2(x, y)| Tup3(*x, *y, 0))
}

fn dbsp_attack(links: &Pairs, runs: &Pairs, exploitable: &Ones, start: &Ones) -> Records {
    let live = runs
        .map_index(|Tup2(h, v)| (*v, *h))
        .join(&exploitable.map_index(|v| (*v, ())), |v, h, _| Tup2(*h, *v));
    let moves = links
        .map_index(|Tup2(s, t)| (*t, *s))
        .join(&live.map_index(|Tup2(h, v)| (*h, *v)), |t, s, v| {
            Tup3(*s, *t, *v)
        });
    let hops = moves.map(|Tup3(s, t, _)| Tup2(*s, *t)).distinct();
    let held = links
        .circuit()
        .recursive(|child, held: Stream<_, OrdZSet<u32>>| {
            let hops = hops.delta0(child).map_index(|Tup2(s, t)| (*s, *t));
            let reached = held.map_index(|h| (*h, ())).join(&hops, |_, _, t| *t);
            Ok(start.delta0(child).plus(&reached))
        })
        .unwrap();
    held.map_index(|h| (*h, ())).join(
        &moves.map_index(|Tup3(s, t, v)| (*s, Tup2(*t, *v))),
        |s, _, Tup2(t, v)| Tup3(*s, *t, *v),
    )
}

type Inputs = (
    ZSetHandle<Tup2<u32, u32>>,
    ZSetHandle<Tup2<u32, u32>>,
    ZSetHandle<u32>,
    ZSetHandle<u32>,
);

// One worker, without storage.
fn dbsp_crate(steps: Vec<Step>, attack: bool) {
    let (mut circuit, (inputs, output)) = Runtime::init_circuit(1, move |c| {
        let (links, a) = c.add_input_zset::<Tup2<u32, u32>>();
        let (runs, b) = c.add_input_zset::<Tup2<u32, u32>>();
        let (exploitable, d) = c.add_input_zset::<u32>();
        let (start, e) = c.add_input_zset::<u32>();
        let result = if attack {
            dbsp_attack(&links, &runs, &exploitable, &start)
        } else {
            dbsp_closure(&links)
        };
        let inputs: Inputs = (a, b, d, e);
        let output: OutputHandle<_> = result.accumulate_output();
        Ok((inputs, output))
    })
    .unwrap();
    for step in steps {
        let (mut links, mut runs, mut exploitable, mut start) = (vec![], vec![], vec![], vec![]);
        for c in step.changes {
            match c.relation.as_str() {
                "link" => links.push(Tup2(Tup2(c.a, c.b), c.weight)),
                "runs" => runs.push(Tup2(Tup2(c.a, c.b), c.weight)),
                "exploitable" => exploitable.push(Tup2(c.a, c.weight)),
                _ => start.push(Tup2(c.a, c.weight)),
            }
        }
        let begin = Meter::start();
        inputs.0.append(&mut links);
        inputs.1.append(&mut runs);
        inputs.2.append(&mut exploitable);
        inputs.3.append(&mut start);
        circuit.transaction().unwrap();
        let out = SpineSnapshot::<OrdZSet<Tup3<u32, u32, u32>>>::concat(&output.take_from_all())
            .consolidate();
        let elapsed = begin.stop();
        print(
            &step.event,
            out.iter().map(|(Tup3(x, y, z), _, w)| ((x, y, z), w)),
            elapsed,
        );
    }
    circuit.kill().unwrap();
}

// One worker.
fn differential(steps: Vec<Step>, attack: bool) {
    use differential_dataflow::operators::*;
    timely::execute_directly(move |worker| {
        let out = Rc::new(RefCell::new(HashMap::<Record, isize>::new()));
        let sink = out.clone();
        let mut link = InputSession::<u64, (u32, u32), isize>::new();
        let mut run = InputSession::<u64, (u32, u32), isize>::new();
        let mut exploit = InputSession::<u64, (u32, ()), isize>::new();
        let mut begin = InputSession::<u64, u32, isize>::new();
        let probe = worker.dataflow(|scope| {
            let links = link.to_collection(scope);
            let runs = run.to_collection(scope);
            let exploitable = exploit.to_collection(scope);
            let start = begin.to_collection(scope);
            let result = if attack {
                let live = runs
                    .map(|(h, v)| (v, h))
                    .join_map(exploitable, |v, h, _| (*h, *v));
                let moves = links
                    .map(|(s, t)| (t, s))
                    .join_map(live, |t, s, v| (*s, (*t, *v)));
                let hops = moves.clone().map(|(s, (t, _))| (s, t)).distinct();
                let held = start.clone().iterate(|scope, held| {
                    let hops = hops.enter(scope);
                    held.map(|h| (h, ()))
                        .join_map(hops, |_, _, t| *t)
                        .concat(start.enter(scope))
                        .distinct()
                });
                held.map(|h| (h, ()))
                    .join_map(moves, |s, _, (t, v)| (*s, *t, *v))
            } else {
                links
                    .clone()
                    .iterate(|scope, path| {
                        let links = links.enter(scope);
                        path.map(|(x, y)| (y, x))
                            .join_map(links.clone(), |_, x, z| (*x, *z))
                            .concat(links)
                            .distinct()
                    })
                    .map(|(x, y)| (x, y, 0))
            };
            let (probe, _) = result
                .inspect(move |(r, _, w)| *sink.borrow_mut().entry(*r).or_insert(0) += *w)
                .probe();
            probe
        });
        for (i, step) in steps.into_iter().enumerate() {
            let start = Meter::start();
            for c in step.changes {
                let w = c.weight as isize;
                match c.relation.as_str() {
                    "link" => link.update((c.a, c.b), w),
                    "runs" => run.update((c.a, c.b), w),
                    "exploitable" => exploit.update((c.a, ()), w),
                    _ => begin.update(c.a, w),
                }
            }
            let next = i as u64 + 1;
            link.advance_to(next);
            link.flush();
            run.advance_to(next);
            run.flush();
            exploit.advance_to(next);
            exploit.flush();
            begin.advance_to(next);
            begin.flush();
            worker.step_while(|| probe.less_than(&next));
            let elapsed = start.stop();
            print(
                &step.event,
                out.borrow_mut().drain().map(|(r, w)| (r, w as i64)),
                elapsed,
            );
            out.borrow_mut().shrink_to_fit(); // what a large step took is not held
        }
    });
}
