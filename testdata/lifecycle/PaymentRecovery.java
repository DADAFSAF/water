import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Properties;
import java.util.concurrent.TimeUnit;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.api.common.restartstrategy.RestartStrategies;
import org.apache.flink.api.common.serialization.SimpleStringSchema;
import org.apache.flink.api.common.state.CheckpointListener;
import org.apache.flink.api.common.state.ListState;
import org.apache.flink.api.common.state.ListStateDescriptor;
import org.apache.flink.api.common.time.Time;
import org.apache.flink.connector.kafka.source.KafkaSource;
import org.apache.flink.connector.kafka.source.enumerator.initializer.OffsetsInitializer;
import org.apache.flink.kafka.shaded.org.apache.kafka.clients.producer.KafkaProducer;
import org.apache.flink.kafka.shaded.org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.flink.kafka.shaded.org.apache.kafka.common.serialization.StringSerializer;
import org.apache.flink.runtime.state.FunctionInitializationContext;
import org.apache.flink.runtime.state.FunctionSnapshotContext;
import org.apache.flink.streaming.api.checkpoint.CheckpointedFunction;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.flink.streaming.api.functions.sink.DiscardingSink;
import org.apache.flink.util.Collector;

// Single partition, single task. Visibility ticks drive timers independently of payment time.
public final class PaymentRecovery {
    public static final class RecoveringSnapshot extends PaymentStream.Snapshot
            implements CheckpointedFunction, CheckpointListener {
        private final String directory;
        private final List<String> emitted = new ArrayList<>();
        private transient ListState<String> saved;
        private transient boolean restored;
        private transient boolean resumed;
        private transient long pendingID;
        private transient List<String> pending;

        RecoveringSnapshot(String directory) {
            this.directory = directory;
        }

        @Override
        public void initializeState(FunctionInitializationContext ctx) throws Exception {
            saved = ctx.getOperatorStateStore().getListState(
                    new ListStateDescriptor<>("emitted", String.class));
            restored = ctx.isRestored();
            if (restored) {
                for (String row : saved.get()) emitted.add(row);
                if (emitted.size() != 2) throw new IllegalStateException("Missing initial checkpoint");
                Files.writeString(Path.of(directory, "restored"), Long.toString(ProcessHandle.current().pid()));
            }
        }

        @Override
        public void snapshotState(FunctionSnapshotContext ctx) throws Exception {
            saved.update(emitted);
            pendingID = ctx.getCheckpointId();
            pending = List.copyOf(emitted);
        }

        @Override
        public void notifyCheckpointComplete(long id) throws Exception {
            if (id != pendingID || pending == null) return;
            if (!restored && pending.size() == 2) {
                Path ready = Path.of(directory, "ready");
                if (!Files.exists(ready)) Files.writeString(ready, Long.toString(ProcessHandle.current().pid()));
            }
            if (resumed && pending.size() == 4) {
                Path output = Path.of(directory, "snapshots.csv");
                if (!Files.exists(output)) Files.write(output, pending);
            }
        }

        @Override
        public void processElement(String row, Context ctx, Collector<String> out) throws Exception {
            if (row.startsWith("A,fail,")) {
                if (!restored) throw new IllegalStateException("Injected failure after checkpoint");
                if (resumed || getRuntimeContext().getAttemptNumber() != 1)
                    throw new IllegalStateException("Unexpected retry");
                resumed = true;
                return;
            }
            if (restored && !resumed) throw new IllegalStateException("Incorrect restored Kafka offset");
            if (!row.startsWith("A,tick,")) super.processElement(row, ctx, out);
        }

        @Override
        protected String snapshot(long time, OnTimerContext ctx) throws Exception {
            if (ctx.timerService().currentWatermark() == Long.MAX_VALUE ||
                    (time == 30 && !resumed) || (time == 20 && restored)) {
                throw new IllegalStateException("Unexpected watermark or duplicate timer");
            }
            String value = super.snapshot(time, ctx);
            emitted.add(value);
            if (emitted.size() > 4) throw new IllegalStateException("Repeated output");
            return value;
        }
    }

    private static void send(KafkaProducer<String, String> producer, String... lines) throws Exception {
        for (String line : lines) {
            producer.send(new ProducerRecord<>(PaymentStream.TOPIC, 0, line.substring(0, 1), line)).get();
        }
    }

    private static void await(Path file, org.apache.flink.core.execution.JobClient job) throws Exception {
        long limit = System.nanoTime() + TimeUnit.SECONDS.toNanos(75);
        while (!Files.exists(file)) {
            if (job.getJobStatus().get(5, TimeUnit.SECONDS).isGloballyTerminalState()) {
                job.getJobExecutionResult().get(5, TimeUnit.SECONDS);
                throw new IllegalStateException("Premature end");
            }
            if (System.nanoTime() > limit) throw new IllegalStateException("Timed out waiting for " + file);
            Thread.sleep(100);
        }
    }

    public static void main(String[] args) throws Exception {
        String address = "127.0.0.1:" + Integer.parseInt(args[0]);
        Path output = Path.of(args[1]);
        Properties config = new Properties();
        config.put("bootstrap.servers", address);
        config.put("max.block.ms", "20000");
        try (KafkaProducer<String, String> producer = new KafkaProducer<>(
                config, new StringSerializer(), new StringSerializer())) {
            send(producer, "A,d1,60.00,10,11,1", "A,d2,40.00,10,12,2",
                    "A,d1,60.00,10,11,1", "B,d3,20.00,14,15,4", "A,tick,0,0,21,0");
            boolean remote = args.length == 4;
            var env = remote
                    ? StreamExecutionEnvironment.createRemoteEnvironment("127.0.0.1", Integer.parseInt(args[2]), args[3])
                    : StreamExecutionEnvironment.createLocalEnvironment(1);
            env.setParallelism(1);
            env.enableCheckpointing(500);
            if (remote) {
                // Shared by the local JVMs, separate from either worker's scratch directory.
                env.getCheckpointConfig().setCheckpointStorage(
                        output.resolveSibling("checkpoints").toUri().toString());
            }
            env.getCheckpointConfig().setMaxConcurrentCheckpoints(1);
            env.setRestartStrategy(RestartStrategies.fixedDelayRestart(1, Time.milliseconds(200)));
            var source = KafkaSource.<String>builder().setBootstrapServers(address)
                    .setTopics(PaymentStream.TOPIC).setGroupId("water-recovery")
                    .setStartingOffsets(OffsetsInitializer.earliest())
                    .setValueOnlyDeserializer(new SimpleStringSchema()).build();
            var watermarks = WatermarkStrategy.<String>forMonotonousTimestamps()
                    .withTimestampAssigner((row, previous) -> Long.parseLong(row.split(",")[4]));
            env.fromSource(source, watermarks, "unbounded-payments")
                    .keyBy(row -> row.split(",")[0])
                    .process(new RecoveringSnapshot(output.getParent().toString()))
                    .addSink(new DiscardingSink<>());
            var job = env.executeAsync("Water recovery");
            try {
                await(output.resolveSibling("ready"), job);
                if (remote) await(output.resolveSibling("restored"), job);
                // B receives no post-failure records. Its second timer must survive recovery.
                send(producer, "A,fail,0,0,22,0", "A,d2,35.00,10,30,3",
                        "A,d2,35.00,10,30,3", "A,tick,0,0,31,0");
                await(output, job);
            } finally {
                job.cancel().get(10, TimeUnit.SECONDS);
            }
        }
    }
}
