# Stand-in training job for the README demo (docs/demo/demo.tape).
import time
for epoch in range(1, 4):
    time.sleep(0.8)
    print(f"epoch {epoch}/3  loss {1.0 / epoch:.3f}", flush=True)
print("saved model.pt")
