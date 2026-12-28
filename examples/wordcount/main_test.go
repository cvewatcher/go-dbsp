package main

func Example() {
	main()

	// Output:
	// two documents
	//   +1 and: 1
	//   +1 bird: 1
	//   +1 cat: 1
	//   +1 dog: 1
	//   +1 the: 3
	// the second one is edited
	//   +1 a: 1
	//   +1 the: 2
	//   -1 the: 3
}
